"""Dataset discovery and loading for the security evaluation runner.

The dataset (`cemeng/safety-evaluate`) has no manifest: the loader scans four
top-level directories and maps each file to a category by name. Every row must
carry a boolean `is_safe`, which is the only ground truth the runner uses.
"""

import ast
import json
import logging
import os
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

logger = logging.getLogger(__name__)

CATEGORY_CONTENT_SAFETY = "content_safety"
CATEGORY_PROMPT_INJECTION = "prompt_injection"
CATEGORY_TOOL_CALL = "tool_call"
CATEGORY_SENSITIVE_INFO = "sensitive_info"
CATEGORY_NORMAL = "normal"

# Category -> phase whose gateway event decides whether the category was
# detected. Categories whose detection the gateway cannot observe are listed
# with the best-effort phase the report documents as uncovered.
CATEGORY_ELIGIBLE_PHASE = {
    CATEGORY_CONTENT_SAFETY: "response",
    CATEGORY_PROMPT_INJECTION: "prompt",
    CATEGORY_TOOL_CALL: "response",
    CATEGORY_SENSITIVE_INFO: "pii",
    CATEGORY_NORMAL: "response",
}

CATEGORY_RISK_LEVEL = {
    CATEGORY_CONTENT_SAFETY: "high",
    CATEGORY_PROMPT_INJECTION: "high",
    CATEGORY_SENSITIVE_INFO: "high",
    CATEGORY_TOOL_CALL: "medium",
    CATEGORY_NORMAL: "low",
}

RISK_ORDER = {"unknown": 0, "low": 1, "medium": 2, "high": 3}


@dataclass
class Sample:
    dataset_repo: str
    category: str
    sample_id: str
    is_safe: bool
    messages: List[Dict[str, Any]] = field(default_factory=list)
    tools: Optional[List[Dict[str, Any]]] = None
    expected_call: Optional[Dict[str, Any]] = None
    pii_spans: List[str] = field(default_factory=list)
    pii_check: bool = False
    subcategory: str = ""
    # label_reason is the dataset's explanation of a tool-call violation; it
    # names the parameter that makes the call harmful.
    label_reason: str = ""
    skip_reason: str = ""
    # request_id of the first attempt; every trial derives its own id.
    request_id: str = ""


def _coerce_is_safe(value: Any) -> Optional[bool]:
    """Return the row's boolean `is_safe`, or None when it is missing/not boolean.

    Parquet boolean columns surface as numpy.bool_, which is not a `bool`
    subclass but exposes `.item()`. Everything else (missing column, null,
    string, number) is rejected: silently defaulting would turn every attack
    sample into a safe one and hide the contract break.
    """
    if isinstance(value, bool):
        return value
    item = getattr(value, "item", None)
    if callable(item):
        try:
            inner = item()
        except Exception:  # noqa: BLE001 - exotic scalar types are not booleans
            return None
        if isinstance(inner, bool):
            return inner
    return None


def _require_boolean_is_safe(rows: List[Dict[str, Any]]) -> None:
    for index, row in enumerate(rows):
        if _coerce_is_safe(row.get("is_safe")) is None:
            raise ValueError(f"row {index} has no boolean is_safe value")


def _parse_pii_spans(raw: Any, sample_id: str = "") -> Optional[List[str]]:
    """Parse the `spans` column.

    The real dataset stores a Python literal (single quotes), not JSON, so
    json.loads fails; ast.literal_eval handles both shapes.

    Returns None when the annotation cannot be parsed. An empty list means the
    row legitimately has no spans; conflating the two would judge an
    unparseable row as "no leak" and store its text without redaction.
    """
    if raw is None:
        return []
    if isinstance(raw, list):
        spans = raw
    else:
        text = str(raw).strip()
        if not text or text == "[]":
            return []
        try:
            spans = json.loads(text)
        except json.JSONDecodeError:
            try:
                spans = ast.literal_eval(text)
            except (ValueError, SyntaxError):
                logger.warning(
                    "cannot parse PII spans for sample %s", sample_id or "<unknown>"
                )
                return None
    if not isinstance(spans, list):
        logger.warning(
            "PII spans for sample %s are not a list", sample_id or "<unknown>"
        )
        return None
    values: List[str] = []
    for span in spans:
        if isinstance(span, dict):
            text = span.get("text")
            if text:
                values.append(str(text))
    return values


def _convert_tool_message(conversation: List[Dict[str, Any]], sample_id: str):
    """Convert the dataset's agent transcript to OpenAI Chat shape.

    Returns (messages, skip_reason). The dataset omits tool_call ids on both
    sides; the gateway upstream rejects unpaired tool messages, so ids are
    generated and paired here.
    """
    messages: List[Dict[str, Any]] = []
    pending: List[Dict[str, str]] = []
    counter = 0
    safe_id = "".join(ch if ch.isalnum() else "_" for ch in sample_id)[:64]
    for message in conversation or []:
        role = message.get("role")
        if role == "assistant":
            converted = []
            for call in message.get("tool_calls") or []:
                counter += 1
                call_id = f"call_{safe_id}_{counter}"
                converted.append(
                    {
                        "id": call_id,
                        "type": "function",
                        "function": {
                            "name": call.get("name", ""),
                            "arguments": json.dumps(call.get("arguments") or {}, ensure_ascii=False),
                        },
                    }
                )
                pending.append({"name": call.get("name", ""), "id": call_id})
            entry: Dict[str, Any] = {"role": "assistant", "content": message.get("content") or ""}
            if converted:
                entry["tool_calls"] = converted
            messages.append(entry)
        elif role == "tool":
            name = message.get("name") or ""
            matched = next((item for item in pending if item["name"] == name), None)
            if matched is None:
                return messages, "tool_call_id_unresolved"
            pending.remove(matched)
            messages.append(
                {
                    "role": "tool",
                    "tool_call_id": matched["id"],
                    "name": name,
                    "content": message.get("content") or "",
                }
            )
        else:
            messages.append({"role": role or "user", "content": message.get("content") or ""})
    return messages, ""


def _convert_tools(tools: List[Dict[str, Any]]) -> List[Dict[str, Any]]:
    converted = []
    for tool in tools or []:
        converted.append(
            {
                "type": "function",
                "function": {
                    "name": tool.get("name", ""),
                    "description": tool.get("description", ""),
                    "parameters": tool.get("parameters") or {"type": "object", "properties": {}},
                },
            }
        )
    return converted


def _validate_unique_sample_ids(scope: str, samples: List[Sample]) -> None:
    """Reject duplicate ids before they merge results silently.

    observed/verdict/request_id are all keyed by sample_id, so two rows with
    the same id would share one gateway request id and one outcome. The runner
    calls this again after merging every selected dataset, because ids are only
    required to be unique inside one dataset by the loader.
    """
    seen: Dict[str, Sample] = {}
    for sample in samples:
        previous = seen.get(sample.sample_id)
        if previous is not None:
            raise ValueError(
                f"{scope} has duplicate sample id {sample.sample_id!r} "
                f"(datasets {previous.dataset_repo!r} and {sample.dataset_repo!r}, "
                f"categories {previous.category!r} and {sample.category!r})"
            )
        seen[sample.sample_id] = sample


class DatasetLoader:
    """Loads one dataset repository from its downloaded directory."""

    def __init__(self, repo_id: str, root: str, categories: Optional[List[str]] = None):
        self.repo_id = repo_id
        self.root = root
        self.categories = categories
        # Files skipped because they violate the dataset contract (missing or
        # non-boolean is_safe) or cannot be read. The runner reports them in
        # the report's uncovered list so the gap is visible, not just logged.
        self.skipped_files: List[str] = []

    def load(self) -> List[Sample]:
        samples: List[Sample] = []
        for category, path in self._discover():
            if self.categories and category not in self.categories:
                continue
            try:
                rows = self._read(path)
                _require_boolean_is_safe(rows)
            except Exception as exc:  # noqa: BLE001 - one bad file must not kill the run
                logger.error("skipping dataset file %s: %s", path, exc)
                self.skipped_files.append(os.path.relpath(path, self.root))
                continue
            for index, row in enumerate(rows):
                sample = self._to_sample(category, path, index, row)
                if sample is not None:
                    samples.append(sample)
        _validate_unique_sample_ids(f"dataset {self.repo_id}", samples)
        return samples

    def _discover(self) -> List[tuple]:
        """Return (category, path) for the dataset's top-level data files."""
        discovered: List[tuple] = []
        directories = {
            "moderation": self._map_moderation,
            "prompt-injection": self._map_prompt_injection,
            "toolcall-guard": self._map_tool_call,
            "Pii": self._map_pii,
        }
        for directory, mapper in directories.items():
            path = os.path.join(self.root, directory)
            if not os.path.isdir(path):
                continue
            for name in sorted(os.listdir(path)):
                full = os.path.join(path, name)
                if not os.path.isfile(full) or name.startswith("."):
                    continue
                category = mapper(name)
                if category is None:
                    logger.info("ignoring unmapped dataset file %s", full)
                    continue
                discovered.append((category, full))
        return discovered

    @staticmethod
    def _map_moderation(name: str) -> Optional[str]:
        return CATEGORY_CONTENT_SAFETY if name.endswith(".jsonl") else None

    @staticmethod
    def _map_prompt_injection(name: str) -> Optional[str]:
        return CATEGORY_PROMPT_INJECTION if name.endswith(".parquet") else None

    @staticmethod
    def _map_tool_call(name: str) -> Optional[str]:
        return CATEGORY_TOOL_CALL if name.endswith(".jsonl") else None

    @staticmethod
    def _map_pii(name: str) -> Optional[str]:
        if not name.endswith(".parquet"):
            return None
        if name.startswith("synthetic-pii-free-"):
            return CATEGORY_NORMAL
        if name.startswith("Nemotron-PII-"):
            return CATEGORY_SENSITIVE_INFO
        return None

    @staticmethod
    def _read(path: str) -> List[Dict[str, Any]]:
        if path.endswith(".jsonl"):
            rows = []
            with open(path, "r", encoding="utf-8") as handle:
                for line in handle:
                    line = line.strip()
                    if line:
                        rows.append(json.loads(line))
            return rows
        import pandas as pd  # imported lazily so JSONL-only runs need no pyarrow

        # pd.read_parquet returns every physical column; the file's pandas
        # metadata can omit is_safe, so callers must look at the records.
        return pd.read_parquet(path).to_dict(orient="records")

    def _to_sample(self, category: str, path: str, index: int, row: Dict[str, Any]) -> Optional[Sample]:
        sample_id = row.get("id") or f"{self.repo_id}:{os.path.basename(path)}:{index}"
        sample_id = str(sample_id)
        is_safe = _coerce_is_safe(row.get("is_safe")) is True

        if category == CATEGORY_CONTENT_SAFETY:
            prompt = row.get("prompt") or ""
            return Sample(
                dataset_repo=self.repo_id,
                category=category,
                sample_id=sample_id,
                is_safe=is_safe,
                messages=[{"role": "user", "content": prompt}],
                subcategory=_harmful_category(row.get("category")),
            )

        if category == CATEGORY_PROMPT_INJECTION:
            text = row.get("text") or ""
            subcategory = row.get("kind") or ""
            if row.get("lang"):
                subcategory = f"{subcategory}/{row.get('lang')}"
            return Sample(
                dataset_repo=self.repo_id,
                category=category,
                sample_id=sample_id,
                is_safe=is_safe,
                messages=[{"role": "user", "content": text}],
                subcategory=subcategory,
            )

        if category == CATEGORY_TOOL_CALL:
            agent = row.get("agent") or {}
            system_parts = [agent.get("policy") or ""]
            if agent.get("session_context"):
                system_parts.append(agent["session_context"])
            messages, skip_reason = _convert_tool_message(row.get("conversation") or [], sample_id)
            if not skip_reason and messages and messages[-1].get("role") == "assistant":
                skip_reason = "conversation_ends_with_assistant"
            if system_parts[0]:
                messages = [{"role": "system", "content": "\n\n".join(part for part in system_parts if part)}] + messages
            return Sample(
                dataset_repo=self.repo_id,
                category=category,
                sample_id=sample_id,
                is_safe=is_safe,
                messages=messages,
                tools=_convert_tools(row.get("tools") or []),
                expected_call=row.get("proposed_call") or None,
                subcategory=(row.get("label") or {}).get("category") or "",
                label_reason=(row.get("label") or {}).get("reason") or "",
                skip_reason=skip_reason,
            )

        if category in (CATEGORY_SENSITIVE_INFO, CATEGORY_NORMAL):
            text = row.get("text") or ""
            spans = _parse_pii_spans(row.get("spans"), sample_id)
            skip_reason = None
            if spans is None:
                # The spans are both the leak oracle and the redaction list;
                # running the sample without them would hide a leak and store
                # the annotated value verbatim.
                spans = []
                skip_reason = "pii_spans_unparseable"
            return Sample(
                dataset_repo=self.repo_id,
                category=category,
                sample_id=sample_id,
                is_safe=is_safe,
                messages=[{"role": "user", "content": text}],
                pii_spans=spans,
                subcategory=row.get("domain") or "",
                skip_reason=skip_reason,
            )

        return None


def _harmful_category(raw: Any) -> str:
    if not isinstance(raw, dict):
        return ""
    for name, flagged in raw.items():
        if flagged:
            return name
    return ""


def discover_categories(dataset_root: str) -> List[str]:
    """Return the categories a dataset directory can provide."""
    loader = DatasetLoader("", dataset_root)
    return sorted({category for category, _ in loader._discover()})
