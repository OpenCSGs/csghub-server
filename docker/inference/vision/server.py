"""CSGHub vision inference server.

Serves the zero-shot object detection (Grounding DINO / OWLv2) and automatic
whole-image segmentation (SAM) endpoints used by the AIGateway /v1/detections
and /v1/segmentations adapters.

The process loads exactly one model, decided by HF_TASK or, when HF_TASK is not
a task this server knows, by the model's `architectures[0]` fallback table.
Adding a task later means: one ARCH_TO_TASK entry, one REGISTRY descriptor, one
handler function, one route, and the matching registry_tasks.json entry.
"""
import argparse
import base64
import io
import json
import logging
import os
import sys
import threading
import time

import numpy as np
import PIL
import torch
import torchvision
import transformers
import uvicorn
from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, Response
from PIL import Image
from transformers import AutoModelForZeroShotObjectDetection, AutoProcessor, SamModel, SamProcessor

from decode_image import ImageValidationError, decode_image

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
logger = logging.getLogger(__name__)

app = FastAPI(title="CSGHub Vision Inference API", version="1.0.0")


def env_int(name, default):
    value = os.getenv(name)
    if value is None or value == "":
        return default
    return int(value)


def env_float(name, default):
    value = os.getenv(name)
    if value is None or value == "":
        return default
    return float(value)


# One model per process; loaded before uvicorn starts so readiness means ready.
MODEL = None
PROCESSOR = None
TASK = ""
ARCH = ""
DEVICE = "cpu"
MODEL_NAME = ""

MAX_UPLOAD_BYTES = env_int("VISION_MAX_UPLOAD_BYTES", 32 << 20)
MAX_CONCURRENCY = max(1, env_int("VISION_MAX_CONCURRENCY", 4))
MAX_RESPONSE_BYTES = env_int("VISION_MAX_RESPONSE_BYTES", 32 << 20)
MAX_RLE_COUNTS = env_int("VISION_MAX_RLE_COUNTS", 2_000_000)

# SAM runs on a constant 1024x1024 encoder input, so the decoder cost is fixed
# per batch and the only area-proportional term is one full-resolution mask.
SAM_LOW_RES = 256
SAM_INC_BUDGET_BYTES = 512 << 20

_semaphore = threading.BoundedSemaphore(MAX_CONCURRENCY)
_lock = threading.Lock()


class ResponseBudgetExceeded(Exception):
    """Raised by the bounded PNG buffer when a mask would exceed the budget."""


class _BoundedBytesIO(io.BytesIO):
    """BytesIO that refuses writes past a byte limit.

    Pillow writes a PNG in chunks; aborting here keeps the raw bytes bounded by
    the remaining response budget instead of buffering the whole image first.
    """

    def __init__(self, limit):
        super().__init__()
        self._limit = limit

    def write(self, data):
        if self.tell() + len(data) > self._limit:
            raise ResponseBudgetExceeded()
        return super().write(data)


def error_response(status_code, message, code=None, error_type=None, param=None, headers=None):
    if code is None:
        code = {
            400: "invalid_request_error",
            404: "not_found",
            500: "internal_error",
            503: "service_unavailable",
        }.get(status_code, "invalid_request_error")
    if error_type is None:
        error_type = {
            400: "invalid_request_error",
            404: "not_found_error",
            500: "server_error",
            503: "service_unavailable_error",
        }.get(status_code, "invalid_request_error")
    return JSONResponse(
        status_code=status_code,
        content={"error": {"code": code, "message": str(message), "param": param, "type": error_type}},
        headers=headers,
    )


@app.exception_handler(HTTPException)
async def handle_http_exception(request, exc):
    return error_response(exc.status_code, exc.detail, headers=exc.headers)


@app.exception_handler(RequestValidationError)
async def handle_validation_error(request, exc):
    parts = []
    for item in exc.errors():
        location = ".".join(str(part) for part in item.get("loc", ()))
        parts.append(f"{location}: {item.get('msg', 'invalid value')}")
    message = "invalid request: " + "; ".join(parts) if parts else "invalid request"
    return error_response(400, message)


@app.exception_handler(ImageValidationError)
async def handle_image_validation_error(request, exc):
    return error_response(400, str(exc))


@app.exception_handler(Exception)
async def handle_unexpected_error(request, exc):
    logger.exception("unhandled error while serving %s", request.url.path)
    return error_response(500, "internal error while processing the image")


def decode_upload(data):
    """Normalize decode failures into ImageValidationError.

    Keeping the OSError mapping here (one shared entry point) instead of a
    process-wide OSError handler avoids turning unrelated disk errors into 400.
    """
    try:
        return decode_image(data)
    except ImageValidationError:
        raise
    except OSError as exc:
        raise ImageValidationError(f"invalid or unreadable image: {exc}") from exc


def read_model_arch(model_path):
    config_path = os.path.join(model_path, "config.json")
    try:
        with open(config_path, encoding="utf-8") as handle:
            config = json.load(handle)
    except (OSError, ValueError) as exc:
        raise RuntimeError(f"cannot read model config {config_path}: {exc}") from exc
    architectures = config.get("architectures") or []
    return str(architectures[0]) if architectures else ""


def resolve_task(model_path):
    hf_task = (os.getenv("HF_TASK") or "").strip() or "text-generation"
    arch = read_model_arch(model_path)
    derived = ARCH_TO_TASK.get(arch)
    if hf_task in REGISTRY:
        if derived is not None and derived != hf_task:
            raise RuntimeError(
                f"HF_TASK={hf_task} conflicts with architecture {arch!r}, which expects {derived}; "
                "check the repository task tag and weights"
            )
        return hf_task, arch
    if derived is None:
        raise RuntimeError(
            f"cannot resolve a vision task: HF_TASK={hf_task}, architecture={arch!r} is not in "
            f"ARCH_TO_TASK {sorted(ARCH_TO_TASK)}"
        )
    return derived, arch


def load_model(model_path, device, task):
    descriptor = REGISTRY[task]
    model_class, processor_class = descriptor["classes"]
    started = time.time()
    processor = processor_class.from_pretrained(model_path, local_files_only=True)
    model = model_class.from_pretrained(model_path, local_files_only=True)
    model.to(device)
    model.eval()
    actual = next(model.parameters()).device.type
    if actual != device:
        raise RuntimeError(f"model was placed on {actual}, expected {device}")
    logger.info("loaded %s for task %s on %s in %.1fs", type(model).__name__, task, actual, time.time() - started)
    return model, processor


def require_ready():
    if MODEL is None or PROCESSOR is None:
        raise HTTPException(status_code=503, detail="model is not loaded yet", headers={"Retry-After": "5"})


def serve(work):
    """Run inference with a bounded queue.

    Acquire the semaphore before the lock: holding the lock first would park
    every request on the lock and the semaphore would never reject anything.
    """
    require_ready()
    if not _semaphore.acquire(blocking=False):
        raise HTTPException(
            status_code=503,
            detail="too many concurrent requests, please retry later",
            headers={"Retry-After": "5"},
        )
    try:
        with _lock:
            return work()
    finally:
        _semaphore.release()


def parse_labels(raw):
    seen = set()
    labels = []
    total = 0
    for part in (raw or "").split(","):
        label = part.strip()
        if not label or label in seen:
            continue
        if len(label) > 64:
            raise HTTPException(status_code=400, detail=f"label {label!r} is longer than 64 characters")
        seen.add(label)
        labels.append(label)
        total += len(label)
    if not labels:
        raise HTTPException(status_code=400, detail="labels must not be empty")
    if len(labels) > 100:
        raise HTTPException(status_code=400, detail=f"too many labels: {len(labels)}, at most 100 are allowed")
    if total > 1024:
        raise HTTPException(status_code=400, detail=f"labels are too long: {total} characters in total, at most 1024")
    return labels


def normalize_label(text):
    label = str(text or "").strip().rstrip(".").strip()
    return label or "object"


def merge_labels(labels):
    """Mirror GroundingDinoProcessor's candidate-label merge.

    Passing the merged string ourselves keeps labels that contain a dot from
    being mistaken for already-merged text.
    """
    return ". ".join(label.strip().lower() for label in labels) + "."


def run_detection(image, labels, box_threshold, text_threshold, max_boxes):
    model_type = str(MODEL.config.model_type)
    width, height = image.size

    if model_type == "grounding-dino":
        merged = merge_labels(labels)
        inputs = PROCESSOR(images=image, text=merged, return_tensors="pt")
        max_text_len = int(getattr(MODEL.config, "max_text_len", 256)) - 2
        if inputs["input_ids"].shape[1] > max_text_len:
            raise HTTPException(
                status_code=400,
                detail=f"labels are too long for this model: {inputs['input_ids'].shape[1]} tokens, "
                f"at most {max_text_len} are allowed",
            )
        inputs = {key: value.to(DEVICE) for key, value in inputs.items()}
        with torch.inference_mode():
            outputs = MODEL(**inputs)
        outputs.logits = outputs.logits.cpu()
        outputs.pred_boxes = outputs.pred_boxes.cpu()
        result = PROCESSOR.post_process_grounded_object_detection(
            outputs,
            inputs["input_ids"].cpu(),
            threshold=box_threshold,
            text_threshold=text_threshold,
            target_sizes=[(height, width)],
        )[0]
        # text_labels is the current key; labels is the deprecated alias and
        # must not be read when text_labels is present but empty.
        texts = result.get("text_labels")
        if texts is None:
            texts = result.get("labels") or []
    elif model_type == "owlv2":
        tokenizer = PROCESSOR.tokenizer
        max_position = int(MODEL.config.text_config.max_position_embeddings) - 2
        for label in labels:
            tokens = len(tokenizer(label)["input_ids"])
            if tokens > max_position:
                raise HTTPException(
                    status_code=400,
                    detail=f"label {label!r} is too long for this model: {tokens} tokens, "
                    f"at most {max_position} are allowed",
                )
        inputs = PROCESSOR(images=image, text=[labels], return_tensors="pt")
        inputs = {key: value.to(DEVICE) for key, value in inputs.items()}
        with torch.inference_mode():
            outputs = MODEL(**inputs)
        outputs.logits = outputs.logits.cpu()
        outputs.pred_boxes = outputs.pred_boxes.cpu()
        result = PROCESSOR.post_process_grounded_object_detection(
            outputs,
            threshold=box_threshold,
            target_sizes=[(height, width)],
            text_labels=[labels],
        )[0]
        texts = result.get("text_labels") or []
    else:
        raise HTTPException(status_code=500, detail=f"unsupported detection model type {model_type}")

    objects = []
    for score, box, text in zip(result["scores"].tolist(), result["boxes"].tolist(), texts):
        xmin, ymin, xmax, ymax = (float(value) for value in box)
        xmin = min(max(xmin, 0.0), float(width))
        ymin = min(max(ymin, 0.0), float(height))
        xmax = min(max(xmax, 0.0), float(width))
        ymax = min(max(ymax, 0.0), float(height))
        if xmax < xmin:
            xmin, xmax = xmax, xmin
        if ymax < ymin:
            ymin, ymax = ymax, ymin
        objects.append(
            {
                "label": normalize_label(text),
                "score": min(max(float(score), 0.0), 1.0),
                "box": [xmin, ymin, xmax, ymax],
            }
        )

    objects.sort(key=lambda item: item["score"], reverse=True)
    return {"size": [width, height], "objects": objects[:max_boxes]}


def sam_grid(area):
    if area > 20 * 1024 * 1024:
        side, batch = 16, 8
    else:
        side, batch = 32, 64
    side = env_int("VISION_SAM_POINTS_PER_SIDE", side)
    batch = env_int("VISION_SAM_POINTS_PER_BATCH", batch)
    return max(1, side), max(1, batch)


def sam_admit(area, max_masks, points_per_batch):
    """Reject requests whose incremental peak cannot fit the decoder budget.

    The phases do not coexist, so the peak is the maximum of:
      - cross-batch merge: decoder batch + 2x candidates (torch.cat holds the
        old and the new tensor at once),
      - NMS: candidates + the boolean mask_boxes tensor + the selected logits,
      - upscaling: selected logits + one full-resolution mask,
      - encoding: the previous terms plus the response buffers and the
        encoder temporaries (raw PNG + base64, or the counts list + its JSON).
    Weights, image embeddings and the encoder activation are deployment-size
    concerns (they do not depend on request parameters), so they are logged at
    startup instead of failing individual requests.
    """
    top_k = min(3 * max_masks, 1500)
    decoder = points_per_batch * 3 * SAM_LOW_RES * SAM_LOW_RES * 4
    top_k_bytes = top_k * SAM_LOW_RES * SAM_LOW_RES * 2
    kept_bytes = max_masks * SAM_LOW_RES * SAM_LOW_RES * 2
    binary_bytes = top_k * SAM_LOW_RES * SAM_LOW_RES  # bool tensor in mask_boxes
    upscale_bytes = area * 4
    # Encoding holds the accumulated body plus the current mask in three forms
    # (the mask dict's payload, the JSON string and the encoded bytes); each
    # one is bounded by the remaining response budget. The encoder adds its own
    # temporaries on top: a raw PNG plus its base64 string, or the counts list
    # plus its JSON string (~50 bytes per run). Take the larger of the two
    # paths.
    encode_bytes = 3 * MAX_RESPONSE_BYTES + max(2 * MAX_RESPONSE_BYTES, MAX_RLE_COUNTS * 50)
    incremental = max(
        decoder + 2 * top_k_bytes,
        top_k_bytes + binary_bytes + kept_bytes,
        kept_bytes + upscale_bytes,
        kept_bytes + upscale_bytes + encode_bytes,
    )
    if incremental > SAM_INC_BUDGET_BYTES:
        raise HTTPException(
            status_code=400,
            detail=f"requested segmentation would need about {incremental >> 20}MB of incremental memory, "
            f"the limit is {SAM_INC_BUDGET_BYTES >> 20}MB; lower max_masks",
        )
    return incremental


def mask_boxes(masks):
    """Bounding boxes of low-resolution masks, in low-resolution pixels."""
    binary = masks > 0
    rows = binary.any(dim=2)
    cols = binary.any(dim=1)
    height, width = masks.shape[-2:]
    row_index = torch.arange(height).view(1, height)
    col_index = torch.arange(width).view(1, width)
    ymin = torch.where(rows, row_index, height).min(dim=1).values
    ymax = torch.where(rows, row_index, -1).max(dim=1).values
    xmin = torch.where(cols, col_index, width).min(dim=1).values
    xmax = torch.where(cols, col_index, -1).max(dim=1).values
    return torch.stack([xmin, ymin, xmax + 1, ymax + 1], dim=1).float()


def rle_encode(mask, max_counts, index=0):
    """COCO uncompressed RLE; counts are column-major run lengths.

    The run count is measured before any index array is allocated: a 40MP
    checkerboard mask would otherwise build arrays of hundreds of MB before the
    limit is checked.
    """
    flat = mask.T.reshape(-1)
    if flat.size == 0:
        return np.zeros(0, dtype=np.int64)
    transitions = int(np.count_nonzero(flat[1:] != flat[:-1]))
    runs = transitions + 1 + (1 if flat[0] else 0)
    if runs > max_counts:
        raise HTTPException(
            status_code=400,
            detail=f"mask {index} needs {runs} RLE runs, the limit is {max_counts}; "
            "lower max_masks or use a simpler image",
        )
    changes = np.flatnonzero(flat[1:] != flat[:-1]) + 1
    counts = np.diff(np.concatenate(([0], changes, [flat.size])))
    if flat[0]:
        counts = np.concatenate(([0], counts))
    return counts.astype(np.int64)


def rle_counts_json_size(counts):
    """Exact JSON length of counts.tolist(), without building the list.

    Area is capped at 40MP, so a run count has at most 8 digits.
    """
    if counts.size == 0:
        return 2
    digits = np.ones(counts.shape, dtype=np.int64)
    for threshold in (10, 100, 1000, 10000, 100000, 1000000, 10000000):
        digits += counts >= threshold
    # Brackets (2) + commas (n-1) + digits.
    return int(digits.sum()) + counts.size + 1


def png_encode(mask, max_bytes):
    buffer = _BoundedBytesIO(max_bytes)
    # fromarray infers mode "L" for a uint8 2-D array; passing mode explicitly
    # is deprecated since Pillow 11.3. multiply(..., dtype=uint8) avoids the
    # extra temporary that astype(uint8) * 255 would allocate.
    Image.fromarray(np.multiply(mask, 255, dtype=np.uint8)).save(buffer, format="PNG")
    return base64.b64encode(buffer.getbuffer()).decode("ascii")


def png_raw_budget(remaining, meta_len):
    """Largest raw PNG size whose base64 form still fits in remaining bytes.

    base64 expands n raw bytes to 4*ceil(n/3), so a multiple of 3 keeps the
    bound exact. Returns 0 when even the four-byte minimum does not fit.
    """
    avail = remaining - meta_len
    if avail < 4:
        return 0
    return (avail // 4) * 3


def default_max_masks(mask_format):
    """Static per-format default; the gateway applies area-based defaults."""
    return 50 if mask_format == "png" else 100


def response_too_large(index):
    return HTTPException(
        status_code=400,
        detail=f"the response would exceed {MAX_RESPONSE_BYTES >> 20}MB at mask {index}; "
        "lower max_masks or use mask_format=rle",
    )


def run_sam(image, max_masks, points_per_side, points_per_batch):
    """Run the encoder and batched decoder, then return the NMS-selected masks.

    Every encoder/decoder tensor (pixel_values, embeddings, candidates) is local
    to this function, so it is released on return and cannot overlap the
    upscale/encode phase.
    """
    inputs = PROCESSOR(images=image, return_tensors="pt")
    original_sizes = inputs["original_sizes"]
    reshaped_sizes = inputs["reshaped_input_sizes"]
    pixel_values = inputs["pixel_values"].to(device=DEVICE, dtype=MODEL.dtype)
    del inputs
    target_size = int(PROCESSOR.image_processor.pad_size["height"])

    with torch.inference_mode():
        embeddings = MODEL.get_image_embeddings(pixel_values)
        del pixel_values
        _, points, _, point_labels = PROCESSOR.image_processor.generate_crop_boxes(
            image,
            target_size,
            crop_n_layers=0,
            points_per_crop=points_per_side,
            crop_n_points_downscale_factor=1,
            return_tensors="pt",
        )
        points = points[0].to(device=DEVICE, dtype=torch.float32)
        point_labels = point_labels[0].to(device=DEVICE)
        total_points = points.shape[0]

        top_k = min(3 * max_masks, 1500)
        kept_masks = None
        kept_scores = None
        for start in range(0, total_points, points_per_batch):
            batch_points = points[start : start + points_per_batch].unsqueeze(0)
            batch_labels = point_labels[start : start + points_per_batch].unsqueeze(0)
            outputs = MODEL(
                image_embeddings=embeddings,
                input_points=batch_points,
                input_labels=batch_labels,
                multimask_output=True,
            )
            masks = outputs.pred_masks[0].reshape(-1, SAM_LOW_RES, SAM_LOW_RES).to(torch.float16).cpu()
            scores = outputs.iou_scores[0].reshape(-1).float().cpu()
            del outputs
            if kept_masks is None:
                kept_masks, kept_scores = masks, scores
            else:
                kept_masks = torch.cat((kept_masks, masks), dim=0)
                kept_scores = torch.cat((kept_scores, scores), dim=0)
            if kept_masks.shape[0] > top_k:
                top = torch.topk(kept_scores, top_k)
                kept_masks = kept_masks[top.indices]
                kept_scores = top.values

        del embeddings, points, point_labels

        boxes = mask_boxes(kept_masks)
        keep = torchvision.ops.nms(boxes, kept_scores, 0.7)[:max_masks]
        selected_masks = kept_masks[keep]
        selected_scores = kept_scores[keep]
        # Free the candidate tensors before upscaling: keeping them alive would
        # overlap the top-K and the per-mask upscale peaks.
        del kept_masks, kept_scores, boxes, keep

    return selected_masks, selected_scores, original_sizes, reshaped_sizes


def encode_segmentation(width, height, masks, scores, original_sizes, reshaped_sizes, mask_format):
    """Upscale and encode one mask at a time into a bounded JSON body.

    Each mask's full-resolution array, encoded payload and JSON bytes are local
    to encode_mask, so consecutive masks never overlap in memory. The body is
    assembled by the caller: mutating it inside the closure would make it a
    local of the closure and break the read of its current length.
    """
    body = bytearray(b'{"size":[%d,%d],"masks":[' % (width, height))

    def encode_mask(index, separator):
        # Reserve the separator and the closing "]}".
        remaining = max(0, MAX_RESPONSE_BYTES - len(body) - separator - 2)

        low_res = masks[index].unsqueeze(0).unsqueeze(0).float()
        full = PROCESSOR.image_processor.post_process_masks(
            [low_res], original_sizes, reshaped_sizes, mask_threshold=0.0, binarize=True
        )[0][0][0].numpy()

        rows = np.flatnonzero(full.any(axis=1))
        cols = np.flatnonzero(full.any(axis=0))
        if rows.size == 0 or cols.size == 0:
            return None
        mask = {
            "score": min(max(float(scores[index]), 0.0), 1.0),
            "box": [float(cols[0]), float(rows[0]), float(cols[-1] + 1), float(rows[-1] + 1)],
            "size": [height, width],
        }
        if mask_format == "rle":
            counts = rle_encode(full, MAX_RLE_COUNTS, index)
            # Exact JSON size, so a mask that fits is never rejected by the
            # worst-case estimate. The list is only built when it fits.
            base_len = len(json.dumps(mask, separators=(",", ":")))
            if base_len + 10 + rle_counts_json_size(counts) > remaining:
                raise response_too_large(index)
            mask["counts"] = counts.tolist()
        else:
            # Exact metadata length: adding "png" costs the key plus the quoted
            # base64 value (,"png":"" = 9 bytes before the payload).
            meta_len = len(json.dumps(mask, separators=(",", ":"))) + len(',"png":""')
            max_raw = png_raw_budget(remaining, meta_len)
            try:
                mask["png"] = png_encode(full, max_raw)
            except ResponseBudgetExceeded:
                raise response_too_large(index) from None
            if len(mask["png"]) + meta_len > remaining:
                raise response_too_large(index)
        chunk = json.dumps(mask, separators=(",", ":")).encode("utf-8")
        if len(chunk) > remaining:
            raise response_too_large(index)
        return chunk

    first = True
    for index in range(masks.shape[0]):
        chunk = encode_mask(index, 0 if first else 1)
        if chunk is None:
            continue
        if not first:
            body += b","
        body += chunk
        first = False
    body += b"]}"
    if len(body) > MAX_RESPONSE_BYTES:
        raise HTTPException(
            status_code=400,
            detail=f"the response is {len(body)} bytes, the limit is {MAX_RESPONSE_BYTES}; "
            "lower max_masks or use mask_format=rle",
        )
    return bytes(body)


def run_segmentation(image, mode, max_masks, mask_format):
    if mode != "auto":
        raise HTTPException(status_code=400, detail=f"unsupported mode {mode!r}; only auto is available")
    if mask_format not in ("rle", "png"):
        raise HTTPException(status_code=400, detail=f"unsupported mask_format {mask_format!r}; use rle or png")
    limit = 50 if mask_format == "png" else 500
    if max_masks is None:
        max_masks = default_max_masks(mask_format)
    if max_masks < 1 or max_masks > limit:
        raise HTTPException(
            status_code=400,
            detail=f"max_masks must be between 1 and {limit} for mask_format={mask_format}",
        )

    width, height = image.size
    area = width * height
    points_per_side, points_per_batch = sam_grid(area)
    incremental = sam_admit(area, max_masks, points_per_batch)
    logger.info(
        "sam request: %dx%d (%d pixels), points_per_side=%d, points_per_batch=%d, max_masks=%d, "
        "mask_format=%s, incremental_peak=%dMB",
        width,
        height,
        area,
        points_per_side,
        points_per_batch,
        max_masks,
        mask_format,
        incremental >> 20,
    )

    selected_masks, selected_scores, original_sizes, reshaped_sizes = run_sam(
        image, max_masks, points_per_side, points_per_batch
    )
    payload = encode_segmentation(
        width, height, selected_masks, selected_scores, original_sizes, reshaped_sizes, mask_format
    )
    return Response(content=payload, media_type="application/json")


def read_upload(file):
    """Read an upload without buffering an oversized body first.

    Starlette knows the part size after parsing; when it is available the
    request is rejected before read() copies the file into memory.
    """
    size = getattr(file, "size", None)
    if size is not None and size > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=400, detail=f"file is larger than {MAX_UPLOAD_BYTES} bytes")
    data = file.file.read()
    if len(data) > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=400, detail=f"file is larger than {MAX_UPLOAD_BYTES} bytes")
    return data


def detect_route(
    file: UploadFile = File(...),
    labels: str = Form(...),
    box_threshold: float = Form(0.3),
    text_threshold: float = Form(0.25),
    max_boxes: int = Form(100),
):
    def work():
        data = read_upload(file)
        image = decode_upload(data)
        parsed_labels = parse_labels(labels)
        if not 0.0 <= box_threshold <= 1.0:
            raise HTTPException(status_code=400, detail="box_threshold must be between 0 and 1")
        if not 0.0 <= text_threshold <= 1.0:
            raise HTTPException(status_code=400, detail="text_threshold must be between 0 and 1")
        if max_boxes < 1 or max_boxes > 500:
            raise HTTPException(status_code=400, detail="max_boxes must be between 1 and 500")
        return run_detection(image, parsed_labels, box_threshold, text_threshold, max_boxes)

    return serve(work)


def segment_route(
    file: UploadFile = File(...),
    mode: str = Form("auto"),
    max_masks: int | None = Form(None),
    mask_format: str = Form("rle"),
):
    def work():
        data = read_upload(file)
        image = decode_upload(data)
        return run_segmentation(image, (mode or "auto").strip(), max_masks, (mask_format or "rle").strip())

    return serve(work)


# Task registry: one complete descriptor per task, not just a handler name.
# Phase 2 adds entries here (depth-estimation, image-classification,
# object-detection, image-segmentation, background-removal) together with the
# matching ARCH_TO_TASK rows, handler functions and registry_tasks.json update.
REGISTRY = {
    "zero-shot-object-detection": {
        "classes": (AutoModelForZeroShotObjectDetection, AutoProcessor),
        "handler": run_detection,
        "route": "/detect",
    },
    "mask-generation": {
        "classes": (SamModel, SamProcessor),
        "handler": run_segmentation,
        "route": "/segment",
    },
}

# Fallback when HF_TASK is not a task this server serves. Fixed-class detection
# (DETR / RT-DETR / YOLO) is a separate task and must not be merged here.
ARCH_TO_TASK = {
    "GroundingDinoForObjectDetection": "zero-shot-object-detection",
    "Owlv2ForObjectDetection": "zero-shot-object-detection",
    "SamModel": "mask-generation",
}


def verify_registry():
    """Assert REGISTRY matches the shared task manifest at startup.

    The Dockerfile performs the same check with ast, but someone could patch
    the file inside a running image; fail fast instead of serving a task the
    gateway believes exists.
    """
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "registry_tasks.json")
    try:
        with open(path, encoding="utf-8") as handle:
            expected = sorted(json.load(handle))
    except (OSError, ValueError) as exc:
        raise RuntimeError(f"cannot read task manifest {path}: {exc}") from exc
    actual = sorted(REGISTRY)
    if actual != expected:
        raise RuntimeError(f"REGISTRY tasks {actual} do not match {path}: {expected}")


def register_routes(task):
    if task == "zero-shot-object-detection":
        app.add_api_route(REGISTRY[task]["route"], detect_route, methods=["POST"])
    elif task == "mask-generation":
        app.add_api_route(REGISTRY[task]["route"], segment_route, methods=["POST"])
    else:
        raise RuntimeError(f"no route registered for task {task}")


@app.get("/health")
def health():
    return {
        "status": "ok",
        "task": TASK,
        "tasks": sorted(REGISTRY),
        "arch": ARCH,
        "device": DEVICE,
        "model": MODEL_NAME,
        "protocol": 1,
    }


def main():
    parser = argparse.ArgumentParser(description="CSGHub vision inference API server")
    parser.add_argument("--host", default="0.0.0.0", help="Bind host")
    parser.add_argument("--port", type=int, default=8000, help="Bind port")
    parser.add_argument("--device", default=os.getenv("VISION_DEVICE", "cuda"), help="cuda or cpu")
    parser.add_argument("--model-path", required=True, help="Local model directory")
    args, unknown_args = parser.parse_known_args()
    if unknown_args:
        logger.warning("Ignoring unsupported server args: %s", unknown_args)

    device = args.device.strip() or "cuda"
    if device.startswith("cuda") and not torch.cuda.is_available():
        raise RuntimeError("--device cuda was requested but torch.cuda.is_available() is false")

    verify_registry()
    task, arch = resolve_task(args.model_path)
    model, processor = load_model(args.model_path, device, task)

    global MODEL, PROCESSOR, TASK, ARCH, DEVICE, MODEL_NAME
    MODEL = model
    PROCESSOR = processor
    TASK = task
    ARCH = arch
    DEVICE = device
    MODEL_NAME = os.path.basename(args.model_path.rstrip("/"))

    register_routes(task)

    parameters = sum(parameter.numel() * parameter.element_size() for parameter in model.parameters())
    logger.info(
        "vision server ready: task=%s arch=%s device=%s model=%s weights=%dMB torch=%s torchvision=%s "
        "transformers=%s pillow=%s",
        TASK,
        ARCH,
        DEVICE,
        MODEL_NAME,
        parameters >> 20,
        torch.__version__,
        torchvision.__version__,
        transformers.__version__,
        PIL.__version__,
    )
    logger.info("Vision API server starting on http://%s:%s", args.host, args.port)
    uvicorn.run(app, host=args.host, port=args.port)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # fail fast: a half-ready process must not look healthy
        logger.error("vision server failed to start: %s", exc)
        sys.exit(1)
