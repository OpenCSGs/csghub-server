"""Image decoding for the vision and easyocr inference images.

Each image keeps its own copy under its engine directory, like entry.py. The
two copies must stay byte-identical: TestDecodeImageCopiesMatch fails when they
drift. A divergent I;16 handling silently produces dark or black images, which
no request would report as an error, so the copies are checked in CI.

This module deliberately has no FastAPI dependency: it raises
ImageValidationError for client-side problems and lets callers map that to an
HTTP 400.
"""
import io

import numpy as np
from PIL import Image, ImageOps, UnidentifiedImageError

# Pillow's own decompression-bomb guard warns at ~89.5MP and raises at ~179MP.
# Both are far above the platform limit, so disable it and enforce our own
# limits on the file header before decoding anything.
Image.MAX_IMAGE_PIXELS = None

MAX_PIXELS = 40 * 1024 * 1024
MAX_EDGE = 8192


class ImageValidationError(Exception):
    """The uploaded bytes are not a decodable image or exceed the limits."""


def decode_image(data: bytes) -> Image.Image:
    """Decode image bytes into an RGB PIL image.

    Order matters: read the header, validate, then rotate, then downscale by
    mode, then convert. Downscaling must happen before convert("RGB") because
    Pillow's I;16 -> RGB behavior differs across versions and can clip to white.
    """
    if not data:
        raise ImageValidationError("empty image body")

    try:
        img = Image.open(io.BytesIO(data))
    except UnidentifiedImageError as exc:
        raise ImageValidationError(f"unsupported or invalid image: {exc}") from exc
    except Image.DecompressionBombError as exc:
        raise ImageValidationError(f"image is too large: {exc}") from exc

    width, height = img.size
    if width <= 0 or height <= 0:
        raise ImageValidationError(f"invalid image size {width}x{height}")
    if width * height > MAX_PIXELS:
        raise ImageValidationError(
            f"image is {width}x{height} ({width * height} pixels), the limit is {MAX_PIXELS} pixels"
        )
    if max(width, height) > MAX_EDGE:
        raise ImageValidationError(
            f"image is {width}x{height}, the longest edge limit is {MAX_EDGE} pixels"
        )

    img = ImageOps.exif_transpose(img)

    mode = img.mode
    if mode.startswith("I;16") or mode == "I":
        img = _scale_integer_mode(img)
    elif mode == "F":
        raise ImageValidationError("float TIFF images are not supported; convert to 8-bit or 16-bit first")

    return img.convert("RGB")


def _scale_integer_mode(img: Image.Image) -> Image.Image:
    """Scale I / I;16* data to 8-bit by its own maximum.

    Shifting by a fixed number of bits assumes a full-range container: 12-bit
    data stored in 16-bit (0..4095) shifted by 8 leaves only 0..15 and looks
    visibly dark without being black. Scaling by max keeps the contrast for
    both full-range and narrow-range data.
    """
    arr = np.asarray(img)
    peak = int(arr.max()) if arr.size else 0
    if peak <= 0:
        scaled = np.zeros(arr.shape, dtype=np.uint8)
    else:
        scaled = np.clip(arr.astype(np.float32) / float(peak) * 255.0, 0, 255).astype(np.uint8)
    return Image.fromarray(scaled)
