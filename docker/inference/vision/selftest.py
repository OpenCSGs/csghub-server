"""Regression checks for the pure encoding helpers in server.py.

Run inside the vision image (it needs numpy/Pillow, not a model):

    python /etc/csghub/selftest.py

The Dockerfile runs it right after COPY and deletes the file in the same layer.
"""
import base64
import json
import unittest
from types import SimpleNamespace

import numpy as np
import torch
from fastapi import HTTPException

import server


class RLEEncodeTest(unittest.TestCase):
    def test_zero_mask(self):
        mask = np.zeros((2, 2), dtype=bool)
        self.assertEqual(server.rle_encode(mask, 100).tolist(), [4])

    def test_full_mask(self):
        mask = np.ones((2, 2), dtype=bool)
        self.assertEqual(server.rle_encode(mask, 100).tolist(), [0, 4])

    def test_column_major_order(self):
        # First row set: column-major flatten is T,F,T,F -> [0,1,1,1,1].
        mask = np.array([[True, True], [False, False]])
        self.assertEqual(server.rle_encode(mask, 100).tolist(), [0, 1, 1, 1, 1])

    def test_run_limit_is_checked(self):
        mask = np.array([[True, True], [False, False]])
        with self.assertRaises(HTTPException) as ctx:
            server.rle_encode(mask, 4)
        self.assertEqual(ctx.exception.status_code, 400)


class RLEJSONSizeTest(unittest.TestCase):
    def test_matches_actual_json(self):
        rng = np.random.default_rng(7)
        for _ in range(100):
            size = int(rng.integers(0, 40))
            counts = rng.integers(0, 40_000_000, size=size, dtype=np.int64)
            expected = len(json.dumps(counts.tolist(), separators=(",", ":")))
            self.assertEqual(server.rle_counts_json_size(counts), expected)

    def test_digit_boundaries(self):
        counts = np.array([0, 9, 10, 99, 100, 9_999_999, 10_000_000], dtype=np.int64)
        expected = len(json.dumps(counts.tolist(), separators=(",", ":")))
        self.assertEqual(server.rle_counts_json_size(counts), expected)


class BoundedPNGTest(unittest.TestCase):
    def test_encodes_normal_mask(self):
        encoded = server.png_encode(np.ones((16, 16), dtype=bool), 1 << 20)
        self.assertTrue(encoded.startswith("iVBOR"))

    def test_rejects_when_budget_is_too_small(self):
        with self.assertRaises(server.ResponseBudgetExceeded):
            server.png_encode(np.ones((64, 64), dtype=bool), 8)

    def test_raw_budget_is_tight(self):
        # The budget must use every byte that can fit: one more raw byte has to
        # overflow the base64 form.
        for remaining in (64, 1000, 32 << 20):
            for meta_len in (40, 120, 500):
                avail = remaining - meta_len
                if avail < 4:
                    self.assertEqual(server.png_raw_budget(remaining, meta_len), 0)
                    continue
                raw = server.png_raw_budget(remaining, meta_len)
                self.assertLessEqual(4 * ((raw + 2) // 3), avail)
                self.assertGreater(4 * ((raw + 3) // 3), avail)

    def test_exact_size_boundary(self):
        # A PNG that exactly fits the remaining budget is accepted; one byte
        # less is rejected. This is the boundary the 512-byte reserve used to
        # cross in the wrong direction.
        mask = np.zeros((32, 32), dtype=bool)
        mask[4:28, 4:28] = True
        encoded = server.png_encode(mask, 1 << 20)
        raw_len = len(base64.b64decode(encoded))
        self.assertEqual(len(server.png_encode(mask, raw_len)), len(encoded))
        with self.assertRaises(server.ResponseBudgetExceeded):
            server.png_encode(mask, raw_len - 1)


class SAMAdmitTest(unittest.TestCase):
    """Checks the admission formula only.

    The real 1/8/40MP peak is measured in W4 (nvidia-smi plus container RSS);
    a unit test cannot observe the live tensors, so it must not be treated as
    the peak-budget acceptance.
    """

    def test_required_cases_fit(self):
        for area, max_masks, batch in (
            (1 << 20, 100, 64),
            (8 << 20, 100, 64),
            (40 << 20, 100, 8),
            (20 << 20, 500, 64),
            (40 << 20, 500, 8),
        ):
            server.sam_admit(area, max_masks, batch)

    def test_over_budget_is_rejected(self):
        with self.assertRaises(HTTPException) as ctx:
            server.sam_admit(40 << 20, 500, 256)
        self.assertEqual(ctx.exception.status_code, 400)


class DefaultMaxMasksTest(unittest.TestCase):
    def test_per_format(self):
        self.assertEqual(server.default_max_masks("png"), 50)
        self.assertEqual(server.default_max_masks("rle"), 100)


class EncodeSegmentationTest(unittest.TestCase):
    """Checks the per-mask loop that assembles the response body.

    The body used to be extended inside the per-mask closure, which made it a
    closure local: the first mask raised UnboundLocalError at runtime while
    every helper above still passed. The fake processor returns masks without
    a model so this path is covered at build time.
    """

    class _FakeImageProcessor:
        def __init__(self, masks):
            self._masks = list(masks)
            self._calls = 0

        def post_process_masks(self, low_res, original_sizes, reshaped_sizes, mask_threshold=0.0, binarize=True):
            mask = self._masks[self._calls]
            self._calls += 1
            return [torch.from_numpy(mask)[None, None]]

    def setUp(self):
        self._saved = server.PROCESSOR

    def tearDown(self):
        server.PROCESSOR = self._saved

    def _encode(self, masks, scores, mask_format="rle"):
        server.PROCESSOR = SimpleNamespace(image_processor=self._FakeImageProcessor(masks))
        return server.encode_segmentation(
            8,
            8,
            torch.zeros(len(masks), 4, 4),
            torch.tensor(scores, dtype=torch.float32),
            torch.tensor([[8, 8]]),
            torch.tensor([[8, 8]]),
            mask_format,
        )

    def _square(self):
        mask = np.zeros((8, 8), dtype=bool)
        mask[2:6, 2:6] = True
        return mask

    def test_two_masks_produce_valid_json(self):
        payload = self._encode([self._square(), self._square()], [0.9, 0.8])
        data = json.loads(payload)
        self.assertEqual(data["size"], [8, 8])
        self.assertEqual(len(data["masks"]), 2)
        self.assertEqual([round(item["score"], 6) for item in data["masks"]], [0.9, 0.8])
        self.assertEqual(data["masks"][0]["box"], [2.0, 2.0, 6.0, 6.0])
        self.assertEqual(data["masks"][0]["counts"], [18, 4, 4, 4, 4, 4, 4, 4, 18])

    def test_empty_mask_is_skipped_without_stray_comma(self):
        payload = self._encode([np.zeros((8, 8), dtype=bool), self._square()], [0.5, 0.4])
        data = json.loads(payload)
        self.assertEqual(len(data["masks"]), 1)
        self.assertEqual(round(data["masks"][0]["score"], 6), 0.4)

    def test_png_format_is_encoded(self):
        payload = self._encode([self._square()], [0.7], mask_format="png")
        data = json.loads(payload)
        self.assertEqual(len(data["masks"]), 1)
        self.assertTrue(data["masks"][0]["png"].startswith("iVBOR"))


if __name__ == "__main__":
    unittest.main()
