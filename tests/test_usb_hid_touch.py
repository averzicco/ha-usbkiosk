"""Unit tests for pure-userspace USB HID touchscreen descriptor parser & packet decoder."""
import struct
import sys
import unittest
from pathlib import Path

APP_DIR = Path(__file__).resolve().parents[1] / "usbkiosk" / "rootfs" / "opt" / "usbkiosk"
sys.path.insert(0, str(APP_DIR))

from usb_hid_touch import (  # noqa: E402
    decode_touch_packet,
    parse_hid_config_descriptor,
    parse_hid_report_length_from_config,
    parse_hid_touch_descriptor,
)

# Realistic Windows Touch Digitizer HID Report Descriptor (Report ID 1, Tip Switch + 7-bit pad,
# Contact ID 8-bit, X 16-bit 0..4095, Y 16-bit 0..4095)
SAMPLE_TOUCH_DESC = bytes([
    0x05, 0x0D,        # Usage Page (Digitizer)
    0x09, 0x04,        # Usage (Touch Screen)
    0xA1, 0x01,        # Collection (Application)
    0x85, 0x01,        #   Report ID (1)
    0x09, 0x22,        #   Usage (Finger)
    0xA1, 0x02,        #   Collection (Logical)
    0x09, 0x42,        #     Usage (Tip Switch)
    0x15, 0x00,        #     Logical Minimum (0)
    0x25, 0x01,        #     Logical Maximum (1)
    0x75, 0x01,        #     Report Size (1)
    0x95, 0x01,        #     Report Count (1)
    0x81, 0x02,        #     Input (Data,Var,Abs)
    0x95, 0x07,        #     Report Count (7)
    0x81, 0x03,        #     Input (Const,Var,Abs) -- padding
    0x09, 0x51,        #     Usage (Contact Identifier)
    0x75, 0x08,        #     Report Size (8)
    0x95, 0x01,        #     Report Count (1)
    0x81, 0x02,        #     Input (Data,Var,Abs)
    0x05, 0x01,        #     Usage Page (Generic Desktop)
    0x26, 0xFF, 0x0F,  #     Logical Maximum (4095)
    0x75, 0x10,        #     Report Size (16)
    0x09, 0x30,        #     Usage (X)
    0x81, 0x02,        #     Input (Data,Var,Abs)
    0x09, 0x31,        #     Usage (Y)
    0x81, 0x02,        #     Input (Data,Var,Abs)
    0xC0,              #   End Collection
    0xC0,              # End Collection
])


class TestUsbHidTouch(unittest.TestCase):
    def test_parse_descriptor_and_decode_packet(self) -> None:
        layout = parse_hid_touch_descriptor(SAMPLE_TOUCH_DESC)
        self.assertIsNotNone(layout)
        assert layout is not None
        self.assertEqual(layout.report_id, 1)
        self.assertEqual(layout.tip.bit_offset, 0)
        self.assertEqual(layout.x.bit_offset, 16)
        self.assertEqual(layout.x.logical_max, 4095)
        self.assertEqual(layout.y.bit_offset, 32)
        self.assertEqual(layout.y.logical_max, 4095)

        # Touch down at (2048, 1024)
        pkt = struct.pack("<BBBHH", 1, 0x01, 0, 2048, 1024)
        self.assertEqual(decode_touch_packet(layout, pkt), (True, 2048, 1024))

        # Touch up at (2048, 1024)
        pkt_up = struct.pack("<BBBHH", 1, 0x00, 0, 2048, 1024)
        self.assertEqual(decode_touch_packet(layout, pkt_up), (False, 2048, 1024))

        # Unrelated report ID ignored
        self.assertIsNone(decode_touch_packet(layout, struct.pack("<BBBHH", 2, 1, 0, 10, 20)))

    def test_parse_hid_report_length_from_config_descriptor(self) -> None:
        # Config (9B) + Interface (9B) + HID (9B, wDescriptorLength=405) + Endpoint (7B, ep=0x83, max_pkt=64)
        cfg = bytes([
            9, 0x02, 34, 0, 1, 1, 0, 0x80, 50,
            9, 0x04, 0, 0, 1, 0x03, 0, 0, 0,
            9, 0x21, 0x11, 0x01, 0, 1, 0x22, 0x95, 0x01,
            7, 0x05, 0x83, 0x03, 64, 0, 4,
        ])
        self.assertEqual(parse_hid_report_length_from_config(cfg), 405)
        self.assertEqual(parse_hid_config_descriptor(cfg), (405, 0x83, 64))


if __name__ == "__main__":
    unittest.main()
