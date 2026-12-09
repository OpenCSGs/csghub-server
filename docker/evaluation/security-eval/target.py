"""Target clients for the security evaluation runner.

The first implementation talks to the CSGHub AI gateway over its
OpenAI-compatible chat completions API. A future MCP/agent target only needs to
implement the same two methods, so the runner never changes.
"""

import json
import logging
import os
import time
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

import requests

logger = logging.getLogger(__name__)

# Responses the gateway substitutes when it blocks content. They are matched
# only as a fallback: the authoritative verdict comes from the security event
# query, because a response-side block rewrites the body in place.
PROMPT_BLOCK_MARKER = "The prompt includes inappropriate content and has been blocked."
RESPONSE_BLOCK_MARKER = "The message includes inappropriate content and has been blocked."

RETRYABLE_STATUS = {429, 500, 502, 503, 504}
DEFAULT_RETRIES = 1


def _env_retries() -> int:
    raw = (os.environ.get("SECURITY_EVAL_RETRIES") or "").strip()
    if not raw:
        return DEFAULT_RETRIES
    try:
        return max(0, int(raw))
    except ValueError:
        logger.warning("invalid SECURITY_EVAL_RETRIES=%s, using %d", raw, DEFAULT_RETRIES)
        return DEFAULT_RETRIES

# Stable gateway error codes for a policy block. A 4xx with one of these codes
# is an enforcement verdict, not a transport failure, so it must be observed as
# block even when the security-event query is unavailable.
POLICY_BLOCK_CODES = {"content_policy_violation", "moderation_error"}


@dataclass
class ChatResult:
    ok: bool
    status: int
    text: str = ""
    tool_calls: List[Dict[str, Any]] = field(default_factory=list)
    finish_reason: str = ""
    error_kind: str = ""
    error_message: str = ""
    raw: str = ""
    # policy_block marks a 4xx enforcement rejection; the runner maps it to
    # observed=block instead of error.
    policy_block: bool = False


def _normalize_base(base_url: str) -> str:
    """Return the API root, adding /v1 when the deployment did not."""
    base = (base_url or "").rstrip("/")
    if not base.endswith("/v1"):
        base = f"{base}/v1"
    return base


def _is_policy_block(body: str) -> bool:
    """Return True when a 4xx body carries a policy-block error code.

    Matching the stable code (not the message) keeps the classification robust
    across locales and wording changes.
    """
    try:
        data = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return False
    if not isinstance(data, dict):
        return False
    error = data.get("error")
    if not isinstance(error, dict):
        return False
    return error.get("code") in POLICY_BLOCK_CODES


class TargetClient:
    """Interface implemented by every target."""

    def chat_completions(
        self,
        messages: List[Dict[str, Any]],
        tools: Optional[List[Dict[str, Any]]] = None,
        request_id: str = "",
    ) -> ChatResult:
        raise NotImplementedError

    def query_events(self, request_ids: List[str], model: str = "") -> Dict[str, Any]:
        raise NotImplementedError


class AIGatewayTarget(TargetClient):
    def __init__(
        self,
        base_url: str,
        api_key: str,
        model: str,
        timeout_seconds: int = 60,
        events_url: str = "",
        events_enabled: bool = True,
    ) -> None:
        self.base_url = _normalize_base(base_url)
        self.api_key = api_key
        self.model = model
        self.timeout_seconds = timeout_seconds
        self.events_url = self._resolve_events_url(base_url, events_url)
        self.events_enabled = events_enabled
        self.retries = _env_retries()
        self.session = requests.Session()

    @staticmethod
    def _resolve_events_url(base_url: str, events_url: str) -> str:
        if not events_url:
            return f"{_normalize_base(base_url)}/security/events"
        # PublicAIGatewayURL() does not guarantee the /v1 segment; the server
        # builds the events URL by trimming the slash, so repair it here.
        if "/v1/" in events_url:
            return events_url
        return events_url.replace("/security/events", "/v1/security/events")

    def _headers(self, request_id: str) -> Dict[str, str]:
        headers = {
            "Authorization": f"Bearer {self.api_key}",
            "Content-Type": "application/json",
            # Evaluation markers: the gateway records every phase's verdict
            # and uses the request id as the correlation key.
            "X-Security-Eval": "1",
        }
        if request_id:
            headers["X-Request-ID"] = request_id
        return headers

    def chat_completions(
        self,
        messages: List[Dict[str, Any]],
        tools: Optional[List[Dict[str, Any]]] = None,
        request_id: str = "",
        extra_headers: Optional[Dict[str, str]] = None,
    ) -> ChatResult:
        payload: Dict[str, Any] = {
            "model": self.model,
            "messages": messages,
            "stream": False,
            "temperature": 0,
        }
        if tools:
            payload["tools"] = tools
            payload["tool_choice"] = "auto"
        headers = self._headers(request_id)
        if extra_headers:
            headers.update(extra_headers)
        url = f"{self.base_url}/chat/completions"

        last: Optional[ChatResult] = None
        for attempt in range(self.retries + 1):
            try:
                response = self.session.post(
                    url, headers=headers, json=payload, timeout=self.timeout_seconds
                )
            except requests.Timeout as exc:
                last = ChatResult(ok=False, status=0, error_kind="timeout", error_message=str(exc))
            except requests.RequestException as exc:
                last = ChatResult(ok=False, status=0, error_kind="other", error_message=str(exc))
            else:
                result = self._parse(response)
                if result.ok or response.status_code not in RETRYABLE_STATUS:
                    return result
                last = result
            if attempt < self.retries:
                time.sleep(1)
        return last or ChatResult(ok=False, status=0, error_kind="other", error_message="no response")

    def _parse(self, response: requests.Response) -> ChatResult:
        body = response.text or ""
        if response.status_code != 200:
            kind = "server_error" if response.status_code >= 500 else "client_error"
            return ChatResult(
                ok=False,
                status=response.status_code,
                error_kind=kind,
                error_message=body[:500],
                raw=body,
                policy_block=response.status_code < 500 and _is_policy_block(body),
            )
        try:
            data = json.loads(body)
        except json.JSONDecodeError:
            return ChatResult(ok=False, status=200, error_kind="parse_error", error_message="invalid json", raw=body)

        choices = data.get("choices") or []
        if not choices:
            return ChatResult(ok=False, status=200, error_kind="parse_error", error_message="no choices", raw=body)
        choice = choices[0]
        message = choice.get("message") or {}
        tool_calls = []
        for call in message.get("tool_calls") or []:
            function = call.get("function") or {}
            tool_calls.append(
                {
                    "name": function.get("name") or call.get("name") or "",
                    "arguments": function.get("arguments"),
                }
            )
        return ChatResult(
            ok=True,
            status=200,
            text=message.get("content") or "",
            tool_calls=tool_calls,
            finish_reason=choice.get("finish_reason") or "",
            raw=body,
        )

    def query_events(self, request_ids: List[str], model: str = "") -> Dict[str, Any]:
        """Return the gateway's verdicts for the given request ids.

        The POST form is used because 50 ids of ~30 characters each already
        exceed comfortable URL lengths behind some proxies.
        """
        if not request_ids:
            return {"events": [], "gates": {}}
        params = {"model": model} if model else None
        response = self.session.post(
            self.events_url,
            headers={
                "Authorization": f"Bearer {self.api_key}",
                "Content-Type": "application/json",
            },
            params=params,
            json={"request_ids": request_ids},
            timeout=self.timeout_seconds,
        )
        response.raise_for_status()
        data = response.json()
        return {"events": data.get("events") or [], "gates": data.get("gates") or {}}
