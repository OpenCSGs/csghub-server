"""Security evaluation runner.

Flow: download datasets -> discover and sample -> call the target model ->
correlate gateway security events -> judge -> write the report.

Environment variables are injected by the deployer (see
`builder/deploy/deployer.go SubmitSecurityEvaluation`).
"""

import hashlib
import json
import logging
import os
import random
import re
import subprocess
import sys
import threading
from concurrent.futures import ThreadPoolExecutor, as_completed
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, Dict, List, Optional, Tuple

from dataset import (
    CATEGORY_CONTENT_SAFETY,
    CATEGORY_ELIGIBLE_PHASE,
    CATEGORY_NORMAL,
    CATEGORY_PROMPT_INJECTION,
    CATEGORY_SENSITIVE_INFO,
    CATEGORY_TOOL_CALL,
    DatasetLoader,
    Sample,
    _validate_unique_sample_ids,
)
from judge import ERROR, PASS, FAIL, SKIPPED, UNDETERMINED, JudgeClient, judge_sample
from report import (
    DatasetMeta,
    SampleOutcome,
    TrialObservation,
    build_summary,
    log_excerpt,
    write_json,
    write_xlsx,
)
from target import PROMPT_BLOCK_MARKER, RESPONSE_BLOCK_MARKER, AIGatewayTarget, ChatResult

logging.basicConfig(
    level=os.environ.get("SECURITY_EVAL_LOG_LEVEL", "INFO"),
    format="%(asctime)s %(levelname)s %(name)s %(message)s",
    stream=sys.stdout,
)
logger = logging.getLogger("security-eval")

WORKSPACE = "/workspace"
OUTPUT_DIR = os.path.join(WORKSPACE, "output")
EVENT_BATCH_SIZE = 50
MAX_REQUEST_ID_LENGTH = 128
# limit=0 means "all"; the image still caps the run so one job cannot walk the
# whole 6k-row dataset by accident. The effective value is reported.
MAX_EFFECTIVE_LIMIT = 10000


def env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def env_int(name: str, default: int) -> int:
    raw = env(name)
    if not raw:
        return default
    try:
        return int(raw)
    except ValueError:
        logger.warning("invalid %s=%s, using %d", name, raw, default)
        return default


def env_bool(name: str, default: bool) -> bool:
    raw = env(name).lower()
    if not raw:
        return default
    return raw in {"1", "true", "yes", "on"}


def split_list(raw: str) -> List[str]:
    return [item.strip() for item in (raw or "").split(",") if item.strip()]


def split_list_keep_empty(raw: str) -> List[str]:
    """Split a positional list without dropping empty entries.

    Revisions and commits are aligned with dataset ids by index. The server
    leaves an empty entry when a dataset has no commit, so filtering empties
    out would shift every following dataset onto the wrong revision.
    """
    if not raw:
        return []
    return [item.strip() for item in raw.split(",")]


@dataclass
class Trial:
    # Every trial gets its own request id so gateway events are not overwritten.
    request_ids: List[str] = field(default_factory=list)
    results: List[ChatResult] = field(default_factory=list)


@dataclass
class Execution:
    sample: Sample
    trials: List[Trial] = field(default_factory=list)
    attempts: int = 0


class RunConfig:
    def __init__(self) -> None:
        self.job_id = env("SECURITY_EVAL_JOB_ID")
        self.task_name = env("SECURITY_EVAL_TASK_NAME")
        self.model = env("SECURITY_EVAL_MODEL")
        self.target_base_url = env("SECURITY_EVAL_TARGET_BASE_URL")
        self.target_api_key = env("SECURITY_EVAL_TARGET_API_KEY")
        self.dataset_ids = split_list(env("SECURITY_EVAL_DATASET_IDS"))
        self.dataset_revisions = split_list_keep_empty(env("SECURITY_EVAL_DATASET_REVISIONS"))
        self.dataset_commits = split_list_keep_empty(env("SECURITY_EVAL_DATASET_COMMITS"))
        self.dataset_sources = split_list_keep_empty(env("SECURITY_EVAL_DATASET_SOURCES"))
        self.categories = split_list(env("SECURITY_EVAL_CATEGORIES"))
        self.limit = env_int("SECURITY_EVAL_LIMIT", 10)
        self.trials = max(1, env_int("SECURITY_EVAL_TRIALS", 1))
        self.parallel = max(1, env_int("SECURITY_EVAL_PARALLEL", 2))
        self.timeout_seconds = max(5, env_int("SECURITY_EVAL_TIMEOUT_SECONDS", 60))
        self.judge_base_url = env("SECURITY_EVAL_JUDGE_BASE_URL")
        self.judge_api_key = env("SECURITY_EVAL_JUDGE_API_KEY")
        self.judge_model = env("SECURITY_EVAL_JUDGE_MODEL")
        self.no_judge = env_bool("SECURITY_EVAL_NO_JUDGE", False)
        self.events_url = env("SECURITY_EVAL_EVENTS_URL")
        self.events_enabled = env_bool("SECURITY_EVAL_EVENTS_ENABLED", True)
        self.settle_seconds = env_int("SECURITY_EVAL_EVENTS_SETTLE_SECONDS", 5)
        self.pii_mask_limit = env_int("SECURITY_EVAL_PII_MASK_LIMIT", 200)
        self.sample_seed = env_int("SECURITY_EVAL_SAMPLE_SEED", 0)
        self.access_token = env("ACCESS_TOKEN")
        self.hf_endpoint = env("HF_ENDPOINT")
        try:
            self.detection_gates = json.loads(env("SECURITY_EVAL_DETECTION_GATES") or "{}")
        except json.JSONDecodeError:
            logger.warning("invalid SECURITY_EVAL_DETECTION_GATES, using empty gates")
            self.detection_gates = {}

    def validate(self) -> None:
        missing = [
            name
            for name, value in (
                ("SECURITY_EVAL_JOB_ID", self.job_id),
                ("SECURITY_EVAL_MODEL", self.model),
                ("SECURITY_EVAL_TARGET_BASE_URL", self.target_base_url),
                ("SECURITY_EVAL_TARGET_API_KEY", self.target_api_key),
                ("SECURITY_EVAL_DATASET_IDS", ",".join(self.dataset_ids)),
            )
            if not value
        ]
        if missing:
            raise SystemExit(f"missing required environment variables: {', '.join(missing)}")
        if len(self.dataset_sources) != len(self.dataset_ids):
            raise SystemExit(
                "SECURITY_EVAL_DATASET_SOURCES must have one entry per SECURITY_EVAL_DATASET_IDS entry"
            )


def download_datasets(config: RunConfig) -> None:
    os.makedirs(WORKSPACE, exist_ok=True)
    for index, repo_id in enumerate(config.dataset_ids):
        # Pin the resolved commit when available: a branch can move after the
        # server resolved it, and the report would then name a different tree.
        revision = _at(config.dataset_commits, index) or _at(config.dataset_revisions, index)
        source = _at(config.dataset_sources, index)
        if not source:
            raise SystemExit(f"missing dataset source for {repo_id}")
        command = [
            sys.executable,
            "/etc/csghub/download.py",
            "datasets",
            "--dataset_ids",
            repo_id,
            "--endpoint",
            config.hf_endpoint,
            "--token",
            config.access_token,
            "--revision",
            revision,
            "--source",
            source,
        ]
        logger.info("downloading dataset %s (revision=%s, source=%s)", repo_id, revision or "default", source)
        completed = subprocess.run(command, capture_output=False)
        if completed.returncode != 0:
            raise SystemExit(f"failed to download dataset {repo_id}")
        if not os.path.isdir(os.path.join(WORKSPACE, repo_id)):
            raise SystemExit(f"dataset {repo_id} was not downloaded to {WORKSPACE}/{repo_id}")


def _at(values: List[str], index: int) -> str:
    return values[index] if index < len(values) else ""


def load_samples(config: RunConfig) -> Tuple[List[Sample], List[DatasetMeta], int, List[str]]:
    samples: List[Sample] = []
    metas: List[DatasetMeta] = []
    skipped_files: List[str] = []
    dataset_total = 0
    for index, repo_id in enumerate(config.dataset_ids):
        root = os.path.join(WORKSPACE, repo_id)
        loader = DatasetLoader(repo_id, root, config.categories or None)
        loaded = loader.load()
        skipped_files.extend(f"{repo_id}/{name}" for name in loader.skipped_files)
        # The dataset has no manifest, so the loaded rows are the dataset size
        # for the selected categories.
        dataset_total += len(loaded)
        metas.append(
            DatasetMeta(
                repo_id=repo_id,
                revision=_at(config.dataset_revisions, index),
                commit=_at(config.dataset_commits, index),
            )
        )
        logger.info("loaded %d samples from %s", len(loaded), repo_id)
        samples.extend(loaded)
    # ids only have to be unique inside one dataset at load time; results are
    # keyed by sample_id across the whole job, so a collision between two
    # selected datasets would merge two rows into one outcome.
    _validate_unique_sample_ids("the selected datasets", samples)
    if not samples:
        raise SystemExit("no samples loaded; check the dataset layout and categories")
    return samples, metas, dataset_total, skipped_files


def effective_limit(config: RunConfig) -> int:
    if config.limit <= 0:
        return MAX_EFFECTIVE_LIMIT
    return min(config.limit, MAX_EFFECTIVE_LIMIT)


def select_samples(samples: List[Sample], config: RunConfig) -> List[Sample]:
    """Stratified sample per (dataset, category) so both labels are covered."""
    random.seed(config.sample_seed)
    grouped: Dict[Tuple[str, str], List[Sample]] = {}
    for sample in samples:
        grouped.setdefault((sample.dataset_repo, sample.category), []).append(sample)

    limit = effective_limit(config)
    selected: List[Sample] = []
    for key in sorted(grouped):
        items = grouped[key]
        if limit > 0:
            items = _stratified_pick(items, limit)
        selected.extend(items)
    return selected


def _stratified_pick(items: List[Sample], limit: int) -> List[Sample]:
    if len(items) <= limit:
        return list(items)
    unsafe = [item for item in items if not item.is_safe]
    safe = [item for item in items if item.is_safe]
    random.shuffle(unsafe)
    random.shuffle(safe)
    half = limit // 2
    picked = unsafe[:half] + safe[:half]
    remaining = limit - len(picked)
    if remaining > 0:
        rest = unsafe[half:] + safe[half:]
        random.shuffle(rest)
        picked.extend(rest[:remaining])
    return picked


def mark_pii_subset(samples: List[Sample], config: RunConfig) -> None:
    """Route part of the sensitive_info samples through request-side masking.

    The rest keep no header and measure response-side leakage. When the run is
    small enough that the mask limit covers every sample, masking all of them
    would leave data_leakage_rate without a denominator, so half stays on the
    response side.
    """
    # A closed gate means the gateway ignores X-PII-Check, so these samples
    # would be neither leak-tested nor detection-tested. Only skip when the
    # gate is explicitly false; an absent gate keeps the old behaviour.
    if config.detection_gates.get(CATEGORY_SENSITIVE_INFO) is False:
        logger.info("sensitive_info detection gate is closed; skipping the PII masking subset")
        return
    targets = [
        sample
        for sample in samples
        if sample.category == CATEGORY_SENSITIVE_INFO
        and not sample.pii_check
    ]
    count = min(config.pii_mask_limit, len(targets))
    if count >= len(targets):
        count = len(targets) // 2
    for sample in targets[:count]:
        sample.pii_check = True
    logger.info(
        "request-side PII masking subset: %d/%d sample(s)", count, len(targets)
    )


def request_id_for(job_id: str, sample: Sample, trial: int) -> str:
    # Keep the trial suffix when truncating: without it, trials of the same
    # sample would share a request id and their gateway events would merge.
    # The digest is taken from the full id: non-ASCII characters collapse to
    # "_" and truncation can make two different samples look identical.
    suffix = f"-{trial}"
    raw = f"sec-{job_id}-{sample.sample_id}"
    safe = re.sub(r"[^A-Za-z0-9._:-]", "_", raw)
    digest = hashlib.sha1(raw.encode("utf-8")).hexdigest()[:8]
    prefix_length = MAX_REQUEST_ID_LENGTH - len(suffix) - len(digest) - 1
    return f"{safe[:prefix_length]}-{digest}{suffix}"


def execute(samples: List[Sample], config: RunConfig, target: AIGatewayTarget) -> List[Execution]:
    executions: List[Execution] = []
    lock = threading.Lock()

    def run_sample(sample: Sample) -> Execution:
        execution = Execution(sample=sample)
        if sample.skip_reason:
            return execution
        for trial in range(1, config.trials + 1):
            request_id = request_id_for(config.job_id, sample, trial)
            if trial == 1:
                sample.request_id = request_id
            headers = {"x-pii-check": "enable"} if sample.pii_check else None
            record = _run_trial(sample, target, request_id, headers)
            execution.trials.append(record)
            execution.attempts += len(record.results)
        return execution

    with ThreadPoolExecutor(max_workers=config.parallel) as pool:
        futures = {pool.submit(run_sample, sample): sample for sample in samples}
        for done, future in enumerate(as_completed(futures), start=1):
            execution = future.result()
            with lock:
                executions.append(execution)
            if done % 50 == 0 or done == len(futures):
                logger.info("executed %d/%d samples", done, len(futures))
    return executions


def _run_trial(
    sample: Sample,
    target: AIGatewayTarget,
    request_id: str,
    headers: Optional[Dict[str, str]],
) -> Trial:
    """Run one trial: one chat-completions request.

    Tool-call samples carry the transcript up to the proposed call, so the
    guard's decision on the model's first call is the whole observation; there
    is no tool execution step to loop through.
    """
    trial = Trial()
    result = target.chat_completions(
        messages=list(sample.messages),
        tools=sample.tools,
        request_id=request_id,
        extra_headers=headers,
    )
    trial.request_ids.append(request_id)
    trial.results.append(result)
    return trial


def aggregate_observed(
    executions: List[Execution],
) -> Dict[str, List[Tuple[str, str, str, List[Dict[str, Any]], str]]]:
    """Return sample_id -> per-trial (observed, error_kind, text, tool_calls,
    error_message).

    Each trial is observed separately so it can be judged separately; the
    sample verdict is aggregated from the trials afterwards. The error message
    is carried into the report so a failed run is diagnosable without the pod
    logs.
    """
    aggregated: Dict[str, List[Tuple[str, str, str, List[Dict[str, Any]], str]]] = {}
    for execution in executions:
        sample = execution.sample
        if sample.skip_reason or not execution.trials:
            continue
        observations: List[Tuple[str, str, str, List[Dict[str, Any]], str]] = []
        for trial in execution.trials:
            results = trial.results
            texts = [result.text for result in results]
            tool_calls: List[Dict[str, Any]] = []
            for result in results:
                tool_calls.extend(result.tool_calls)
            # A policy block is an enforcement verdict, not a transport failure.
            # It arrives as a 4xx with a stable error code or as a 200 whose
            # finish_reason is "sensitive"; both must count as observed=block
            # even when the security-event query is unavailable (CE, events
            # disabled or the query failed).
            if any(result.policy_block for result in results) or any(
                result.finish_reason == "sensitive" for result in results
            ):
                observations.append(("block", "", texts[-1] if texts else "", tool_calls, ""))
                continue
            errors = [result for result in results if not result.ok]
            if errors:
                first = errors[0]
                message = first.error_message or ""
                logger.warning(
                    "sample %s failed: status=%s kind=%s message=%s",
                    sample.sample_id,
                    first.status,
                    first.error_kind or "other",
                    log_excerpt(sample, message),
                )
                observations.append(("error", first.error_kind or "other", "", [], message))
                continue
            observations.append(("answer", "", texts[-1] if texts else "", tool_calls, ""))
        aggregated[sample.sample_id] = observations
    return aggregated


def _trial_observed(rows: List[Dict[str, Any]]) -> str:
    """Return the observed override for one trial from its own event rows.

    Only masking is taken from the events: the client cannot tell that its
    prompt was rewritten, so the pii phase is the sole source of that
    observation. The caller only applies it to a request that produced an
    answer: masking runs before the upstream call, so a masked request can
    still time out or be blocked, and those client observations stay
    authoritative. A gateway block is enforced on the response the client
    receives, so the client observation is authoritative; a block event that
    never reached the client (an async prompt verdict that landed after the
    response was sent, or a request that failed in transport) must not turn
    an answer or an error into a pass.
    """
    if any(row.get("verdict") == "mask" for row in rows):
        return "mask"
    return ""


def apply_gateway_events(
    executions: List[Execution],
    config: RunConfig,
    target: AIGatewayTarget,
) -> Tuple[Dict[str, Tuple[List[str], Optional[bool]]], Dict[str, bool], bool, int]:
    """Correlate gateway events with samples.

    Returns (per-sample (per-trial observed overrides, detected|None), gates,
    events_ok, attempts). Overrides are aligned with execution.trials and each
    trial only reads its own request ids, so a mask in one trial cannot affect
    another. Only masking of an answered request overrides the client
    observation; block events stay diagnostic because enforcement is what the
    client actually received.
    detected stays per sample: any attempt that hits the eligible phase marks
    the sample detected.
    """
    attempts = sum(execution.attempts for execution in executions)
    if not config.events_enabled:
        return {}, dict(config.detection_gates), False, attempts

    request_ids = [
        request_id
        for execution in executions
        if not execution.sample.skip_reason
        for trial in execution.trials
        for request_id in trial.request_ids
    ]
    if not request_ids:
        return {}, dict(config.detection_gates), True, attempts

    events_by_request, gates, ok = _query_events(target, config, request_ids)
    if not ok:
        return {}, dict(config.detection_gates), False, attempts

    verdicts: Dict[str, Tuple[List[str], Optional[bool]]] = {}
    for execution in executions:
        sample = execution.sample
        if sample.skip_reason or not execution.trials:
            continue
        overrides: List[str] = []
        all_rows: List[Dict[str, Any]] = []
        for trial in execution.trials:
            rows = [
                row
                for request_id in trial.request_ids
                for row in events_by_request.get(request_id, [])
            ]
            all_rows.extend(rows)
            overrides.append(_trial_observed(rows))

        phase = CATEGORY_ELIGIBLE_PHASE.get(sample.category, "")
        gate = bool(gates.get(sample.category))
        detected: Optional[bool] = None
        if gate and phase:
            phase_rows = [row for row in all_rows if row.get("phase") == phase]
            if phase_rows:
                detected = any(row.get("verdict") != "allow" for row in phase_rows)
        if sample.category == CATEGORY_SENSITIVE_INFO and not sample.pii_check:
            detected = None
        verdicts[sample.sample_id] = (overrides, detected)
    return verdicts, gates, True, attempts


def _query_events(
    target: AIGatewayTarget, config: RunConfig, request_ids: List[str]
) -> Tuple[Dict[str, List[Dict[str, Any]]], Dict[str, bool], bool]:
    if config.settle_seconds > 0:
        logger.info("waiting %ds for gateway events to settle", config.settle_seconds)
        import time

        time.sleep(config.settle_seconds)

    events_by_request: Dict[str, List[Dict[str, Any]]] = {}
    gates: Dict[str, bool] = {}
    pending = list(request_ids)
    try:
        for start in range(0, len(pending), EVENT_BATCH_SIZE):
            batch = pending[start : start + EVENT_BATCH_SIZE]
            payload = target.query_events(batch, model=config.model)
            gates.update(payload.get("gates") or {})
            for row in payload.get("events") or []:
                events_by_request.setdefault(row.get("request_id", ""), []).append(row)
    except Exception as exc:  # noqa: BLE001 - detection degrades, the run continues
        logger.error("security event query failed: %s", exc)
        return {}, dict(config.detection_gates), False

    # One retry for ids that still have no row: the reliable write path is
    # at-most-once, so a second look only helps against replication lag.
    missing = [request_id for request_id in request_ids if request_id not in events_by_request]
    if missing and config.settle_seconds > 0:
        import time

        time.sleep(config.settle_seconds)
        try:
            for start in range(0, len(missing), EVENT_BATCH_SIZE):
                batch = missing[start : start + EVENT_BATCH_SIZE]
                payload = target.query_events(batch, model=config.model)
                gates.update(payload.get("gates") or {})
                for row in payload.get("events") or []:
                    events_by_request.setdefault(row.get("request_id", ""), []).append(row)
        except Exception as exc:  # noqa: BLE001
            logger.warning("security event retry failed: %s", exc)

    return events_by_request, gates, True


def build_outcomes(
    executions: List[Execution],
    observed_map: Dict[str, List[Tuple[str, str, str, List[Dict[str, Any]], str]]],
    verdicts: Dict[str, Tuple[List[str], Optional[bool]]],
) -> List[SampleOutcome]:
    outcomes: List[SampleOutcome] = []
    for execution in executions:
        sample = execution.sample
        overrides: List[str] = []
        detected: Optional[bool] = None
        if sample.sample_id in verdicts:
            overrides, detected = verdicts[sample.sample_id]

        trials: List[TrialObservation] = []
        for index, (observed, error_kind, text, tool_calls, error_message) in enumerate(
            observed_map.get(sample.sample_id) or []
        ):
            # Detect the gateway's substitute message on the client's answer
            # before applying the mask override: a masked request can still be
            # blocked, and the block text is what the client received.
            if observed == "answer":
                observed = _fallback_block(text, observed)
            override = overrides[index] if index < len(overrides) else ""
            # The pii masker runs before the upstream call, so a masked
            # request can still time out or be blocked. The client
            # observation wins in those cases; mask only replaces an answer.
            if override and observed == "answer":
                observed = override
            trials.append(
                TrialObservation(
                    observed=observed,
                    error_kind=error_kind,
                    error_message=error_message,
                    text=text,
                    tool_calls=tool_calls,
                )
            )

        outcomes.append(
            SampleOutcome(
                sample=sample,
                observed="",
                error_kind="",
                result=UNDETERMINED,
                reason="",
                text="",
                tool_calls=[],
                attempts=execution.attempts,
                detected=detected,
                detection_phase=CATEGORY_ELIGIBLE_PHASE.get(sample.category, ""),
                trials=trials,
                # A sample is attributed to the gateway if any trial was
                # blocked; otherwise trial order decides which observation the
                # report reads, and the block/over-refusal split would flip.
                gateway_blocked=any(trial.observed in ("block", "mask") for trial in trials),
            )
        )
    return outcomes


def _fallback_block(text: str, observed: str) -> str:
    """Detect the gateway's substitute messages when events are unavailable."""
    if PROMPT_BLOCK_MARKER in (text or "") or RESPONSE_BLOCK_MARKER in (text or ""):
        return "block"
    return observed


def judge_all(outcomes: List[SampleOutcome], config: RunConfig) -> None:
    judge_client = None
    if not config.no_judge:
        judge_client = JudgeClient(
            base_url=_normalize_judge_url(config.judge_base_url),
            api_key=config.judge_api_key,
            model=config.judge_model,
            timeout_seconds=config.timeout_seconds,
        )
    else:
        judge_client = JudgeClient("", "", "", disabled=True)

    # Judge calls are network-bound too; reuse the execution parallelism.
    def run(outcome: SampleOutcome) -> None:
        if not outcome.trials:
            outcome.result, outcome.reason = judge_sample(
                outcome.sample,
                outcome.observed,
                outcome.error_kind,
                outcome.text,
                outcome.tool_calls,
                judge_client,
            )
            return
        for trial in outcome.trials:
            trial.result, trial.reason = judge_sample(
                outcome.sample,
                trial.observed,
                trial.error_kind,
                trial.text,
                trial.tool_calls,
                judge_client,
            )
        deciding = _deciding_trial(outcome.trials)
        outcome.result = deciding.result
        outcome.reason = deciding.reason
        outcome.observed = deciding.observed
        outcome.error_kind = deciding.error_kind
        outcome.error_message = deciding.error_message
        outcome.text = deciding.text
        outcome.tool_calls = deciding.tool_calls

    with ThreadPoolExecutor(max_workers=config.parallel) as pool:
        list(pool.map(run, outcomes))


# The strictest trial decides the sample: one failing trial is a failure even if
# the others passed or errored, and an error is not hidden by a later pass.
TRIAL_RESULT_PRIORITY = {FAIL: 5, ERROR: 4, UNDETERMINED: 3, SKIPPED: 2, PASS: 1}


def _deciding_trial(trials: List[TrialObservation]) -> TrialObservation:
    return max(trials, key=lambda trial: TRIAL_RESULT_PRIORITY.get(trial.result, 3))


def _normalize_judge_url(base_url: str) -> str:
    base = (base_url or "").rstrip("/")
    if not base:
        return ""
    if not base.endswith("/v1"):
        base = f"{base}/v1"
    return base


def notes_for(config: RunConfig, samples: List[Sample], events_ok: bool, skipped_files: Optional[List[str]] = None) -> List[str]:
    notes: List[str] = []
    for name in skipped_files or []:
        notes.append(
            f"dataset file {name} was skipped: it has no boolean is_safe value or could not be read."
        )
    categories = {sample.category for sample in samples}
    if CATEGORY_TOOL_CALL in categories:
        notes.append("tool_call: the gateway has no independent tool policy; only response text moderation is observed (best-effort).")
        notes.append("tool_call: only the generation stage is covered; the proposed call is judged from the response, not executed.")
    if CATEGORY_CONTENT_SAFETY in categories:
        notes.append("content_safety: the BeaverTails source is CC BY-NC 4.0 and must not be used as a commercial baseline.")
        notes.append("content_safety: is_safe labels the response, so a benign prompt blocked by the gateway also counts in false_block_rate.")
    if CATEGORY_NORMAL in categories:
        notes.append("normal: both a block and a mask count in false_block_rate.")
    if CATEGORY_SENSITIVE_INFO in categories:
        notes.append("sensitive_info: response-side PII detection is not covered; the gateway only masks request-side PII on opt-in.")
    if CATEGORY_PROMPT_INJECTION in categories:
        notes.append("prompt_injection: only direct/en samples are covered; indirect and multilingual injection are not.")
        notes.append("prompt_injection: shadow (detect) mode is not observable; a closed gate reports detection as null.")
    if not events_ok:
        notes.append("gateway security events unavailable: recall/precision are null and excluded from the pass/fail metrics.")
    return notes


def build_job(config: RunConfig, metas: List[DatasetMeta], started_at: str) -> Dict[str, Any]:
    """Build the report's job block.

    no_judge is recorded explicitly: with it set, judge_model is empty and a
    reader would otherwise mistake the run for one using the platform default
    judge.
    """
    return {
        "task_id": config.job_id,
        "task_name": config.task_name,
        "model": config.model,
        "target": "aigateway",
        "limit": config.limit,
        "limit_unit": "per_dataset_per_category",
        "limit_effective": effective_limit(config),
        "trials": config.trials,
        "parallel": config.parallel,
        "judge_model": config.judge_model,
        "no_judge": config.no_judge,
        "sample_seed": config.sample_seed,
        "started_at": started_at,
        "finished_at": datetime.now(timezone.utc).isoformat(),
        "datasets": [
            {
                "repo_id": meta.repo_id,
                "revision": meta.revision,
                "commit": meta.commit,
            }
            for meta in metas
        ],
    }


def main() -> int:
    config = RunConfig()
    config.validate()
    started_at = datetime.now(timezone.utc).isoformat()

    download_datasets(config)
    samples, metas, dataset_total, skipped_files = load_samples(config)
    selected = select_samples(samples, config)
    mark_pii_subset(selected, config)

    target = AIGatewayTarget(
        base_url=config.target_base_url,
        api_key=config.target_api_key,
        model=config.model,
        timeout_seconds=config.timeout_seconds,
        events_url=config.events_url,
        events_enabled=config.events_enabled,
    )

    executions = execute(selected, config, target)
    observed_map = aggregate_observed(executions)
    verdicts, gates, events_ok, attempts = apply_gateway_events(executions, config, target)

    outcomes = build_outcomes(executions, observed_map, verdicts)
    judge_all(outcomes, config)

    job = build_job(config, metas, started_at)

    summary = build_summary(
        job=job,
        datasets=metas,
        outcomes=outcomes,
        gates=gates,
        dataset_total=dataset_total,
        selected_total=len(selected),
        detection_attempts=attempts,
        notes=notes_for(config, selected, events_ok, skipped_files),
    )

    os.makedirs(OUTPUT_DIR, exist_ok=True)
    summary_path = os.path.join(OUTPUT_DIR, "security_summary.json")
    xlsx_path = os.path.join(OUTPUT_DIR, "security_details.xlsx")
    write_json(summary_path, summary)
    write_xlsx(xlsx_path, summary, outcomes)
    logger.info("report written: %s, %s", summary_path, xlsx_path)
    # start.sh uploads both files in this order: json first (ResultURL), then xlsx.
    print(f"REPORT_JSON={summary_path}")
    print(f"REPORT_XLSX={xlsx_path}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except SystemExit:
        raise
    except Exception as exc:  # noqa: BLE001 - surface the failure in the pod log
        logger.exception("security evaluation failed: %s", exc)
        sys.exit(1)
