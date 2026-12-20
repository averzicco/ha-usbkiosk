"""Unit tests for the C DisplayLink DL-1x5 dirty-span + RLE encoder (udl_enc.c)."""
import ctypes
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SRC = ROOT / "usbkiosk" / "rootfs" / "opt" / "usbkiosk" / "udl_enc.c"


class TestUdlEncoder(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls._tmp = tempfile.TemporaryDirectory()
        cls._so = Path(cls._tmp.name) / "libudl_enc.so"
        subprocess.run(
            ["gcc", "-O3", "-shared", "-fPIC", "-Wall", "-Wextra", str(SRC), "-o", str(cls._so)],
            check=True,
        )
        cls.enc = ctypes.CDLL(str(cls._so))
        cls.enc.udl_diff_encode.argtypes = [
            ctypes.c_void_p, ctypes.c_void_p,
            ctypes.c_int, ctypes.c_int, ctypes.c_int,
            ctypes.c_void_p, ctypes.c_size_t,
        ]
        cls.enc.udl_diff_encode.restype = ctypes.c_size_t

    @classmethod
    def tearDownClass(cls) -> None:
        cls._tmp.cleanup()

    def test_identical_frames_emit_nothing(self) -> None:
        w, h = 16, 4
        prev = (ctypes.c_uint8 * (w * h * 2))()
        curr = (ctypes.c_uint8 * (w * h * 2))()
        out = (ctypes.c_uint8 * 4096)()
        self.assertEqual(self.enc.udl_diff_encode(prev, curr, w, h, 1, out, 4096), 0)

    def test_solid_span_uses_rle_and_syncs_prev(self) -> None:
        w, h = 16, 4
        prev = (ctypes.c_uint8 * (w * h * 2))()
        curr = (ctypes.c_uint8 * (w * h * 2))()
        out = (ctypes.c_uint8 * 4096)()

        for x in range(w):
            curr[(w + x) * 2] = 0x34
            curr[(w + x) * 2 + 1] = 0x12

        n = self.enc.udl_diff_encode(prev, curr, w, h, 1, out, 4096)
        pkt = bytes(out[:n])
        self.assertEqual(pkt[:2], b"\xaf\x69")  # RL16
        self.assertEqual(pkt[5], w)
        self.assertEqual(pkt[6], w)
        self.assertEqual(pkt[7:9], b"\x12\x34")  # swapped to BE
        self.assertEqual(pkt[-2:], b"\xaf\xa0")

        # Second call with no further changes emits 0 bytes
        self.assertEqual(self.enc.udl_diff_encode(prev, curr, w, h, 1, out, 4096), 0)

    def test_unique_pixels_use_raw_with_byte_swap(self) -> None:
        w, h = 16, 4
        prev = (ctypes.c_uint8 * (w * h * 2))()
        curr = (ctypes.c_uint8 * (w * h * 2))()
        out = (ctypes.c_uint8 * 4096)()

        for x in range(w):
            curr[(2 * w + x) * 2] = x
            curr[(2 * w + x) * 2 + 1] = 0xA0 + x

        n = self.enc.udl_diff_encode(prev, curr, w, h, 1, out, 4096)
        pkt = bytes(out[:n])
        self.assertEqual(pkt[:2], b"\xaf\x68")  # RAW16
        self.assertEqual(pkt[5], w)
        self.assertEqual(pkt[6:8], b"\xa0\x00")
        self.assertEqual(pkt[-2:], b"\xaf\xa0")

    def test_chunked_output_flushes_remaining_rows_on_next_call(self) -> None:
        w, h = 32, 4
        prev = (ctypes.c_uint8 * (w * h * 2))()
        curr = (ctypes.c_uint8 * (w * h * 2))()
        for y in range(h):
            for x in range(w):
                curr[(y * w + x) * 2] = (x + y) & 0xFF
                curr[(y * w + x) * 2 + 1] = 0x55

        # Small buffer: fits only 1-2 rows per call
        out = (ctypes.c_uint8 * 100)()
        calls = 0
        while True:
            n = self.enc.udl_diff_encode(prev, curr, w, h, 1, out, 100)
            if n == 0:
                break
            self.assertEqual(bytes(out[n - 2:n]), b"\xaf\xa0")
            calls += 1
            self.assertLess(calls, 10)
        self.assertGreaterEqual(calls, 2)


if __name__ == "__main__":
    unittest.main()
