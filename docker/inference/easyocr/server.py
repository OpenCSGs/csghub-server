"""CSGHub EasyOCR inference server.

Serves POST /ocr for the AIGateway EasyOCR adapter: multipart image upload with
an optional comma-separated language list, answered with a flat line list.

Weights are not downloaded at runtime. The image expects the three EasyOCR files
(craft_mlt_25k.pth, zh_sim_g2.pth, english_g2.pth) in the mounted model
directory; a missing file becomes a 400 with the file name in the message.
"""
import argparse
import logging
import os
import sys
import threading
from collections import OrderedDict

import cv2
import easyocr
import numpy as np
import PIL
import torch
import uvicorn
from easyocr.config import all_lang_list
from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from decode_image import ImageValidationError, decode_image

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
logger = logging.getLogger(__name__)

app = FastAPI(title="CSGHub EasyOCR Inference API", version="1.0.0")

DEFAULT_LANGS = ["ch_sim", "en"]
ALL_LANGS = set(all_lang_list)


def env_int(name, default):
    value = os.getenv(name)
    if value is None or value == "":
        return default
    return int(value)


MAX_UPLOAD_BYTES = env_int("EASYOCR_MAX_UPLOAD_BYTES", 32 << 20)
MAX_CONCURRENCY = max(1, env_int("EASYOCR_MAX_CONCURRENCY", 4))
LANG_CACHE_SIZE = max(1, env_int("EASYOCR_LANG_CACHE_SIZE", 4))
MAX_LANGS_PER_REQUEST = max(1, env_int("EASYOCR_MAX_LANGS", 8))
CANVAS_SIZE = env_int("EASYOCR_CANVAS_SIZE", 2560)

MODEL_PATH = ""

_semaphore = threading.BoundedSemaphore(MAX_CONCURRENCY)
_lock = threading.Lock()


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
    try:
        return decode_image(data)
    except ImageValidationError:
        raise
    except OSError as exc:
        raise ImageValidationError(f"invalid or unreadable image: {exc}") from exc


def parse_lang(raw):
    seen = set()
    langs = []
    for part in (raw or "").split(","):
        lang = part.strip()
        if not lang or lang in seen:
            continue
        seen.add(lang)
        langs.append(lang)
    return langs or list(DEFAULT_LANGS)


def validate_lang(langs):
    if len(langs) > MAX_LANGS_PER_REQUEST:
        raise HTTPException(
            status_code=400,
            detail=f"too many languages: {len(langs)}, at most {MAX_LANGS_PER_REQUEST} per request",
        )
    unknown = [lang for lang in langs if lang not in ALL_LANGS]
    if unknown:
        raise HTTPException(
            status_code=400,
            detail=f"unsupported languages: {', '.join(unknown)}; see /health for the loaded weights",
        )


class ReaderCache:
    """LRU cache of Readers keyed by language group.

    The default group is a separate strong reference: a plain LRU would evict it
    first because it is inserted first. Capacity counts the default group.
    """

    def __init__(self, default_reader, capacity, gpu, model_dir):
        self.default_key = tuple(DEFAULT_LANGS)
        self.default_reader = default_reader
        self.capacity = capacity
        self.evictable = max(0, capacity - 1)
        self.gpu = gpu
        self.model_dir = model_dir
        self.cache = OrderedDict()
        self.lock = threading.Lock()

    def build(self, key):
        try:
            return easyocr.Reader(
                list(key),
                gpu=self.gpu,
                model_storage_directory=self.model_dir,
                download_enabled=False,
                verbose=False,
            )
        except FileNotFoundError as exc:
            raise HTTPException(
                status_code=400,
                detail=f"missing EasyOCR weights for {','.join(key)}: {exc}",
            ) from exc
        except PermissionError as exc:
            raise HTTPException(
                status_code=400,
                detail=f"EasyOCR model directory is not usable: {exc}",
            ) from exc
        except ValueError as exc:
            raise HTTPException(
                status_code=400,
                detail=f"cannot load EasyOCR for {','.join(key)}: {exc}",
            ) from exc

    def get(self, langs):
        key = tuple(langs)
        if key == self.default_key:
            return self.default_reader
        with self.lock:
            reader = self.cache.get(key)
            if reader is not None:
                self.cache.move_to_end(key)
                return reader
            reader = self.build(key)
            self.cache[key] = reader
            while len(self.cache) > self.evictable:
                self.cache.popitem(last=False)
            return reader

    def size(self):
        with self.lock:
            return 1 + len(self.cache)


READER_CACHE = None


def serve(work):
    if READER_CACHE is None:
        raise HTTPException(status_code=503, detail="model is not loaded yet", headers={"Retry-After": "5"})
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


def available_weights(model_dir):
    try:
        names = sorted(os.listdir(model_dir))
    except OSError:
        return []
    return [name for name in names if name.endswith(".pth")]


def read_upload(file):
    """Read an upload without buffering an oversized body first."""
    size = getattr(file, "size", None)
    if size is not None and size > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=400, detail=f"file is larger than {MAX_UPLOAD_BYTES} bytes")
    data = file.file.read()
    if len(data) > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=400, detail=f"file is larger than {MAX_UPLOAD_BYTES} bytes")
    return data


@app.post("/ocr")
def ocr_route(file: UploadFile = File(...), lang: str = Form("ch_sim,en")):
    def work():
        langs = parse_lang(lang)
        validate_lang(langs)
        data = read_upload(file)
        image = decode_upload(data)
        # readtext only accepts ndarray/bytes/str; a 3-channel ndarray is
        # interpreted as BGR, so convert explicitly instead of reversing a view.
        array = cv2.cvtColor(np.asarray(image), cv2.COLOR_RGB2BGR)
        reader = READER_CACHE.get(langs)
        results = reader.readtext(array, canvas_size=CANVAS_SIZE, mag_ratio=1.0, detail=1, paragraph=False)
        lines = []
        for bbox, text, score in results:
            lines.append(
                {
                    "text": str(text),
                    "score": float(score),
                    "bbox": [[float(point[0]), float(point[1])] for point in bbox],
                }
            )
        joined = "\n".join(line["text"] for line in lines if line["text"])
        return {"lines": lines, "text": joined}

    return serve(work)


@app.get("/health")
def health():
    if READER_CACHE is None:
        return {"status": "starting", "protocol": 1}
    return {
        "status": "ok",
        "device": READER_CACHE.default_reader.device,
        "languages": list(DEFAULT_LANGS),
        "models": {name: True for name in available_weights(MODEL_PATH)},
        "lang_cache": READER_CACHE.size(),
        "protocol": 1,
    }


def main():
    parser = argparse.ArgumentParser(description="CSGHub EasyOCR inference API server")
    parser.add_argument("--host", default="0.0.0.0", help="Bind host")
    parser.add_argument("--port", type=int, default=8000, help="Bind port")
    parser.add_argument("--device", default=os.getenv("EASYOCR_DEVICE", "cuda"), help="cuda or cpu")
    parser.add_argument("--model-path", required=True, help="Directory with the EasyOCR weight files")
    args, unknown_args = parser.parse_known_args()
    if unknown_args:
        logger.warning("Ignoring unsupported server args: %s", unknown_args)

    device = (args.device or "cuda").strip()
    if device not in ("cuda", "cpu"):
        raise RuntimeError(f"unsupported device {device!r}, use cuda or cpu")
    gpu = device == "cuda"
    if gpu and not torch.cuda.is_available():
        raise RuntimeError("--device cuda was requested but torch.cuda.is_available() is false")
    if not os.path.isdir(args.model_path):
        raise RuntimeError(f"model path does not exist: {args.model_path}")

    global MODEL_PATH, READER_CACHE
    MODEL_PATH = args.model_path

    logger.info("loading EasyOCR default languages %s from %s", DEFAULT_LANGS, MODEL_PATH)
    default_reader = easyocr.Reader(
        DEFAULT_LANGS,
        gpu=gpu,
        model_storage_directory=MODEL_PATH,
        download_enabled=False,
        verbose=False,
    )
    READER_CACHE = ReaderCache(default_reader, LANG_CACHE_SIZE, gpu, MODEL_PATH)

    logger.info(
        "easyocr server ready: device=%s languages=%s lang_cache_size=%d canvas_size=%d easyocr=%s "
        "torch=%s pillow=%s",
        default_reader.device,
        DEFAULT_LANGS,
        LANG_CACHE_SIZE,
        CANVAS_SIZE,
        easyocr.__version__,
        torch.__version__,
        PIL.__version__,
    )
    logger.info("EasyOCR API server starting on http://%s:%s", args.host, args.port)
    uvicorn.run(app, host=args.host, port=args.port)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # fail fast: a half-ready process must not look healthy
        logger.error("easyocr server failed to start: %s", exc)
        sys.exit(1)
