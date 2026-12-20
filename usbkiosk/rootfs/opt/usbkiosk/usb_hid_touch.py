"""Pure-userspace USB HID touchscreen reader via libusb-1.0.

Used automatically when /dev/input/event* is blocked by container cgroups
(e.g. Home Assistant OS with Protection Mode enabled). Parses the standard
USB HID Digitizer Report Descriptor to locate Tip Switch (0x0D:0x42),
X (0x01:0x30), and Y (0x01:0x31) — works on SiS HID Touch (266e:0110) and
other standard Windows Touch Digitizer USB HID panels.
"""
from __future__ import annotations

import ctypes
import ctypes.util
import glob
import json
import logging
import os
import struct
from dataclasses import asdict, dataclass
from pathlib import Path

LOG = logging.getLogger("usbkiosk.usb_hid_touch")

DEFAULT_TOUCH_DEVICES: list[tuple[int, int]] = [
    (0x266E, 0x0110),  # MultimediaLink / SiS HID Touch Controller (MIMO VUE HD)
]


@dataclass(frozen=True)
class FieldSpec:
    bit_offset: int
    bit_size: int
    logical_min: int
    logical_max: int


@dataclass(frozen=True)
class TouchReportLayout:
    report_id: int  # 0 if no report ID byte precedes the payload
    tip: FieldSpec
    x: FieldSpec
    y: FieldSpec


def _signed_val(raw: bytes) -> int:
    if not raw:
        return 0
    return int.from_bytes(raw, "little", signed=True)


def _unsigned_val(raw: bytes) -> int:
    if not raw:
        return 0
    return int.from_bytes(raw, "little", signed=False)


def parse_hid_touch_descriptor(desc: bytes) -> TouchReportLayout | None:
    """Parse a USB HID Report Descriptor and return the first contact's layout."""
    usage_page = 0
    logical_min = 0
    logical_max = 0
    report_size = 0
    report_count = 0
    report_id = 0
    stack: list[tuple[int, int, int, int, int, int]] = []

    usages: list[tuple[int, int]] = []
    usage_min: tuple[int, int] | None = None
    usage_max: tuple[int, int] | None = None

    # Track bit offset per report_id (excluding the 1-byte report_id prefix)
    bit_offsets: dict[int, int] = {}
    # Collected first-contact fields per report_id
    fields_by_report: dict[int, dict[str, FieldSpec]] = {}

    i = 0
    n = len(desc)
    while i < n:
        b = desc[i]
        i += 1
        if b == 0xFE:  # Long item
            if i + 1 >= n:
                break
            data_len = desc[i]
            i += 2 + data_len
            continue

        size = b & 0x03
        if size == 3:
            size = 4
        item_type = (b >> 2) & 0x03
        tag = (b >> 4) & 0x0F
        if i + size > n:
            break
        raw = desc[i:i + size]
        i += size

        if item_type == 1:  # Global
            if tag == 0:
                usage_page = _unsigned_val(raw)
            elif tag == 1:
                logical_min = _signed_val(raw)
            elif tag == 2:
                logical_max = _unsigned_val(raw) if logical_min >= 0 else _signed_val(raw)
            elif tag == 7:
                report_size = _unsigned_val(raw)
            elif tag == 8:
                report_id = _unsigned_val(raw)
            elif tag == 9:
                report_count = _unsigned_val(raw)
            elif tag == 10:
                stack.append((usage_page, logical_min, logical_max, report_size, report_count, report_id))
            elif tag == 11 and stack:
                usage_page, logical_min, logical_max, report_size, report_count, report_id = stack.pop()
        elif item_type == 2:  # Local
            if tag == 0:
                if size == 4:
                    u = _unsigned_val(raw)
                    usages.append(((u >> 16) & 0xFFFF, u & 0xFFFF))
                else:
                    usages.append((usage_page, _unsigned_val(raw)))
            elif tag == 1:
                u = _unsigned_val(raw)
                usage_min = ((u >> 16) & 0xFFFF, u & 0xFFFF) if size == 4 else (usage_page, u)
            elif tag == 2:
                u = _unsigned_val(raw)
                usage_max = ((u >> 16) & 0xFFFF, u & 0xFFFF) if size == 4 else (usage_page, u)
        elif item_type == 0:  # Main
            if tag == 8:  # Input
                flags = _unsigned_val(raw)
                is_const = bool(flags & 0x01)
                cur_bit = bit_offsets.get(report_id, 0)

                expanded: list[tuple[int, int]] = []
                if usages:
                    expanded = list(usages)
                elif usage_min is not None and usage_max is not None and usage_min[0] == usage_max[0]:
                    expanded = [(usage_min[0], u) for u in range(usage_min[1], usage_max[1] + 1)]

                if not is_const and report_size > 0 and report_count > 0:
                    rep_fields = fields_by_report.setdefault(report_id, {})
                    for idx in range(report_count):
                        if expanded:
                            u_pair = expanded[idx] if idx < len(expanded) else expanded[-1]
                        else:
                            u_pair = (0, 0)
                        f_bit = cur_bit + idx * report_size
                        if u_pair == (0x0D, 0x42) and "tip" not in rep_fields:
                            rep_fields["tip"] = FieldSpec(f_bit, report_size, logical_min, logical_max)
                        elif u_pair == (0x01, 0x30) and "x" not in rep_fields:
                            rep_fields["x"] = FieldSpec(f_bit, report_size, logical_min, logical_max)
                        elif u_pair == (0x01, 0x31) and "y" not in rep_fields:
                            rep_fields["y"] = FieldSpec(f_bit, report_size, logical_min, logical_max)

                bit_offsets[report_id] = cur_bit + report_size * report_count

            # Main items always reset local state
            usages.clear()
            usage_min = None
            usage_max = None

    for rid, rfields in fields_by_report.items():
        if "tip" in rfields and "x" in rfields and "y" in rfields:
            return TouchReportLayout(
                report_id=rid,
                tip=rfields["tip"],
                x=rfields["x"],
                y=rfields["y"],
            )
    return None


def extract_bits(payload: bytes, bit_offset: int, bit_size: int) -> int:
    """Extract an unsigned little-endian bitfield from payload."""
    byte_off = bit_offset // 8
    bit_shift = bit_offset % 8
    need_bytes = (bit_shift + bit_size + 7) // 8
    if byte_off + need_bytes > len(payload):
        return 0
    val = int.from_bytes(payload[byte_off:byte_off + need_bytes], "little", signed=False)
    return (val >> bit_shift) & ((1 << bit_size) - 1)


def decode_touch_packet(layout: TouchReportLayout, data: bytes) -> tuple[bool, int, int] | None:
    """Decode raw USB HID interrupt packet into (tip_down, raw_x, raw_y) or None."""
    if not data:
        return None
    if layout.report_id != 0:
        if data[0] != layout.report_id:
            return None
        payload = data[1:]
    else:
        payload = data
    tip = extract_bits(payload, layout.tip.bit_offset, layout.tip.bit_size) != 0
    raw_x = extract_bits(payload, layout.x.bit_offset, layout.x.bit_size)
    raw_y = extract_bits(payload, layout.y.bit_offset, layout.y.bit_size)
    return tip, raw_x, raw_y


def parse_hid_config_descriptor(cfg_desc: bytes) -> tuple[int | None, int | None, int | None]:
    """Parse a raw USB Configuration Descriptor.

    Returns (wDescriptorLength, interrupt_in_ep, max_packet_size).
    """
    report_len: int | None = None
    ep_in: int | None = None
    max_pkt: int | None = None
    i = 0
    n = len(cfg_desc)
    while i + 2 <= n:
        b_len = cfg_desc[i]
        b_type = cfg_desc[i + 1]
        if b_len < 2 or i + b_len > n:
            break
        # HID class descriptor (0x21)
        if b_type == 0x21 and b_len >= 9 and report_len is None:
            num_desc = cfg_desc[i + 5]
            off = i + 6
            for _ in range(num_desc):
                if off + 3 > i + b_len:
                    break
                if cfg_desc[off] == 0x22:
                    report_len = struct.unpack_from("<H", cfg_desc, off + 1)[0]
                    break
                off += 3
        # Endpoint descriptor (0x05): Interrupt (bmAttributes & 3 == 3) + IN (addr & 0x80)
        elif b_type == 0x05 and b_len >= 7 and ep_in is None:
            ep_addr = cfg_desc[i + 2]
            bm_attr = cfg_desc[i + 3]
            if (ep_addr & 0x80) and (bm_attr & 0x03) == 0x03:
                ep_in = ep_addr
                max_pkt = struct.unpack_from("<H", cfg_desc, i + 4)[0] & 0x07FF
        i += b_len
    return report_len, ep_in, max_pkt


def parse_hid_report_length_from_config(cfg_desc: bytes) -> int | None:
    """Backwards-compatible helper returning only HID wDescriptorLength."""
    return parse_hid_config_descriptor(cfg_desc)[0]


class UsbHidTouchDevice:
    """Reads touch reports directly from a USB HID touchscreen over libusb-1.0."""

    def __init__(self, vid: int, pid: int):
        self.vid = vid
        self.pid = pid
        lib_path = ctypes.util.find_library("usb-1.0")
        if not lib_path:
            raise RuntimeError("libusb-1.0 not found")
        self._u = ctypes.CDLL(lib_path)
        self._setup_signatures()
        self._ctx = ctypes.c_void_p()
        self._handle = None
        self._detached_kernel = False
        self.layout: TouchReportLayout | None = None
        self.ep_in: int = 0x81
        self.max_pkt: int = 64

    def _setup_signatures(self) -> None:
        u = self._u
        u.libusb_init.argtypes = [ctypes.POINTER(ctypes.c_void_p)]
        u.libusb_open_device_with_vid_pid.argtypes = [
            ctypes.c_void_p, ctypes.c_uint16, ctypes.c_uint16
        ]
        u.libusb_open_device_with_vid_pid.restype = ctypes.c_void_p
        u.libusb_kernel_driver_active.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_detach_kernel_driver.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_attach_kernel_driver.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_claim_interface.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_release_interface.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_control_transfer.argtypes = [
            ctypes.c_void_p, ctypes.c_uint8, ctypes.c_uint8,
            ctypes.c_uint16, ctypes.c_uint16, ctypes.c_char_p,
            ctypes.c_uint16, ctypes.c_uint,
        ]
        u.libusb_interrupt_transfer.argtypes = [
            ctypes.c_void_p, ctypes.c_uint8, ctypes.c_char_p,
            ctypes.c_int, ctypes.POINTER(ctypes.c_int), ctypes.c_uint,
        ]
        u.libusb_close.argtypes = [ctypes.c_void_p]
        u.libusb_exit.argtypes = [ctypes.c_void_p]

    def _cache_paths(self) -> list[Path]:
        fname = f"touch_layout_{self.vid:04x}_{self.pid:04x}.json"
        data_dir = Path(os.environ.get("KIOSK_DATA_DIR", "/data"))
        return [data_dir / fname, Path("/tmp") / fname]

    def _load_cached_layout(self) -> TouchReportLayout | None:
        for cache_path in self._cache_paths():
            if not cache_path.exists():
                continue
            try:
                d = json.loads(cache_path.read_text())
                return TouchReportLayout(
                    report_id=int(d["report_id"]),
                    tip=FieldSpec(**d["tip"]),
                    x=FieldSpec(**d["x"]),
                    y=FieldSpec(**d["y"]),
                )
            except Exception:
                continue
        return None

    def _save_cached_layout(self, layout: TouchReportLayout) -> None:
        raw = json.dumps(asdict(layout))
        for cache_path in self._cache_paths():
            try:
                cache_path.parent.mkdir(parents=True, exist_ok=True)
                cache_path.write_text(raw)
                return
            except OSError:
                continue

    def _read_sysfs_descriptor(self) -> bytes | None:
        pattern = f"/sys/bus/hid/devices/*{self.vid:04X}:{self.pid:04X}*/report_descriptor"
        for p in glob.glob(pattern):
            try:
                data = Path(p).read_bytes()
                if data:
                    LOG.info("Read %d-byte HID report descriptor from %s", len(data), p)
                    return data
            except OSError:
                pass
        return None

    def _read_config_info(self) -> tuple[int | None, int | None, int | None]:
        """Query USB Configuration Descriptor for (wDescriptorLength, ep_in, max_pkt)."""
        hdr = ctypes.create_string_buffer(9)
        n = self._u.libusb_control_transfer(
            self._handle, 0x80, 0x06, 0x0200, 0, hdr, 9, 1000
        )
        if n < 4:
            return None, None, None
        total_len = struct.unpack_from("<H", hdr.raw, 2)[0]
        if total_len < 9 or total_len > 4096:
            return None, None, None
        full = ctypes.create_string_buffer(total_len)
        n2 = self._u.libusb_control_transfer(
            self._handle, 0x80, 0x06, 0x0200, 0, full, total_len, 1000
        )
        if n2 <= 0:
            return None, None, None
        return parse_hid_config_descriptor(full.raw[:n2])

    def open(self) -> bool:
        self.close()

        # Read HID report descriptor from sysfs BEFORE detaching kernel HID driver
        sysfs_desc = self._read_sysfs_descriptor()

        if self._u.libusb_init(ctypes.byref(self._ctx)) != 0:
            return False
        handle = self._u.libusb_open_device_with_vid_pid(self._ctx, self.vid, self.pid)
        if not handle:
            self._u.libusb_exit(self._ctx)
            self._ctx = ctypes.c_void_p()
            return False
        self._handle = handle

        if self._u.libusb_kernel_driver_active(handle, 0) == 1:
            rc = self._u.libusb_detach_kernel_driver(handle, 0)
            if rc != 0:
                LOG.warning("Could not detach kernel HID driver on %04x:%04x: rc=%d", self.vid, self.pid, rc)
                self.close()
                return False
            self._detached_kernel = True

        if self._u.libusb_claim_interface(handle, 0) != 0:
            LOG.warning("Could not claim interface 0 on %04x:%04x", self.vid, self.pid)
            self.close()
            return False

        # Discover exact Interrupt IN endpoint, max packet size, and HID report length
        exact_len, ep_in, max_pkt = self._read_config_info()
        if ep_in is not None:
            self.ep_in = ep_in
        if max_pkt is not None and max_pkt > 0:
            self.max_pkt = max_pkt

        layout = None
        if sysfs_desc:
            layout = parse_hid_touch_descriptor(sysfs_desc)
        if not layout:
            layout = self._load_cached_layout()
        if not layout:
            # Query exact wDescriptorLength first, then fall back to common sizes
            candidates = [exact_len] if exact_len else []
            for fallback_len in (512, 256, 1024):
                if fallback_len not in candidates:
                    candidates.append(fallback_len)
            for req_len in candidates:
                desc_buf = ctypes.create_string_buffer(req_len)
                n = self._u.libusb_control_transfer(
                    handle, 0x81, 0x06, 0x2200, 0, desc_buf, req_len, 2000
                )
                if n > 0:
                    layout = parse_hid_touch_descriptor(desc_buf.raw[:n])
                    if layout:
                        break

        if not layout:
            LOG.warning("Could not obtain HID touch descriptor for %04x:%04x", self.vid, self.pid)
            self.close()
            return False

        self._save_cached_layout(layout)
        self.layout = layout
        LOG.info(
            "Opened USB HID touch %04x:%04x directly via libusb (ep=0x%02x, max_pkt=%d, report_id=%d, X=[%d..%d], Y=[%d..%d])",
            self.vid, self.pid, self.ep_in, self.max_pkt, layout.report_id,
            layout.x.logical_min, layout.x.logical_max,
            layout.y.logical_min, layout.y.logical_max,
        )
        return True

    def read_event(self, timeout_ms: int = 200) -> tuple[bool, int, int] | None:
        """Read next touch event. Raises OSError on disconnect; returns None on timeout."""
        if not self._handle or not self.layout:
            raise OSError("Device not open")
        buf = ctypes.create_string_buffer(self.max_pkt)
        transferred = ctypes.c_int(0)
        rc = self._u.libusb_interrupt_transfer(
            self._handle, self.ep_in, buf, self.max_pkt, ctypes.byref(transferred), timeout_ms
        )
        if rc == -7:  # LIBUSB_ERROR_TIMEOUT
            return None
        if rc != 0:
            raise OSError(f"libusb_interrupt_transfer failed: rc={rc}")
        return decode_touch_packet(self.layout, buf.raw[:transferred.value])

    def close(self) -> None:
        if self._handle:
            try:
                self._u.libusb_release_interface(self._handle, 0)
            except Exception:
                pass
            if self._detached_kernel:
                try:
                    self._u.libusb_attach_kernel_driver(self._handle, 0)
                except Exception:
                    pass
                self._detached_kernel = False
            self._u.libusb_close(self._handle)
            self._handle = None
        if self._ctx:
            self._u.libusb_exit(self._ctx)
            self._ctx = ctypes.c_void_p()
