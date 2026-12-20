"""Pure-userspace DisplayLink DL-1x5 (libusb-1.0) display driver."""
from __future__ import annotations

import ctypes
import ctypes.util
import logging
import struct
import threading
from pathlib import Path

from .base import DisplayDriver, DisplayProfile, DisplayTimings

LOG = logging.getLogger("usbkiosk.dl1x5")

EP_OUT = 0x01
STD_CHANNEL_KEY = bytes([
    0x57, 0xCD, 0xDC, 0xA7, 0x1C, 0x88, 0x5E, 0x15,
    0x60, 0xFE, 0xC6, 0x97, 0x16, 0x3D, 0x47, 0xF2,
])

MIMO_VUE_HD_TIMINGS = DisplayTimings(
    width=1280,
    height=800,
    hsync_start=1300,
    hsync_end=1330,
    htotal=1440,
    vsync_start=803,
    vsync_end=808,
    vtotal=823,
    pclk_khz=71090,
)

KNOWN_PROFILES: dict[tuple[int, int], DisplayProfile] = {
    (0x17E9, 0x416D): DisplayProfile(
        name="MIMO VUE HD (UM-1080CP-B)",
        vid=0x17E9,
        pid=0x416D,
        timings=MIMO_VUE_HD_TIMINGS,
        hid_brightness_interface=1,
        max_brightness=4,
    ),
}


def _lfsr16(actual_count: int) -> int:
    lv = 0xFFFF
    actual_count &= 0xFFFF
    while actual_count > 0:
        lv = ((lv << 1) | (((lv >> 15) ^ (lv >> 4) ^ (lv >> 2) ^ (lv >> 1)) & 1)) & 0xFFFF
        actual_count -= 1
    return lv


def _set_reg(buf: bytearray, reg: int, val: int) -> None:
    buf.extend((0xAF, 0x20, reg & 0xFF, val & 0xFF))


def _set_reg_16(buf: bytearray, reg: int, val: int) -> None:
    _set_reg(buf, reg, (val >> 8) & 0xFF)
    _set_reg(buf, reg + 1, val & 0xFF)


def _set_reg_16_le(buf: bytearray, reg: int, val: int) -> None:
    _set_reg(buf, reg, val & 0xFF)
    _set_reg(buf, reg + 1, (val >> 8) & 0xFF)


def _set_reg_lfsr16(buf: bytearray, reg: int, val: int) -> None:
    _set_reg_16(buf, reg, _lfsr16(val))


def _parse_edid_dtd(edid: bytes) -> DisplayTimings | None:
    """Parse first Detailed Timing Descriptor from a 128-byte EDID block."""
    if len(edid) < 72 or edid[:8] != b"\x00\xff\xff\xff\xff\xff\xff\x00":
        return None
    pclk = struct.unpack_from("<H", edid, 54)[0] * 10
    if pclk == 0:
        return None
    hact = edid[56] | ((edid[58] & 0xF0) << 4)
    hblank = edid[57] | ((edid[58] & 0x0F) << 8)
    vact = edid[59] | ((edid[61] & 0xF0) << 4)
    vblank = edid[60] | ((edid[61] & 0x0F) << 8)
    hso = edid[62] | ((edid[65] & 0xC0) << 2)
    hsw = edid[63] | ((edid[65] & 0x30) << 4)
    vso = (edid[64] >> 4) | ((edid[65] & 0x0C) << 2)
    vsw = (edid[64] & 0x0F) | ((edid[65] & 0x03) << 4)
    if hact < 320 or vact < 240:
        return None
    return DisplayTimings(
        width=hact,
        height=vact,
        hsync_start=hact + hso,
        hsync_end=hact + hso + hsw,
        htotal=hact + hblank,
        vsync_start=vact + vso,
        vsync_end=vact + vso + vsw,
        vtotal=vact + vblank,
        pclk_khz=pclk,
    )


def _build_modeset_packet(t: DisplayTimings) -> bytes:
    buf = bytearray()
    _set_reg(buf, 0xFF, 0x00)
    _set_reg(buf, 0x00, 0x00)  # 16-bit RGB565
    _set_reg(buf, 0x20, 0x00)
    _set_reg(buf, 0x21, 0x00)
    _set_reg(buf, 0x22, 0x00)
    base8 = t.width * t.height * 2
    _set_reg(buf, 0x26, (base8 >> 16) & 0xFF)
    _set_reg(buf, 0x27, (base8 >> 8) & 0xFF)
    _set_reg(buf, 0x28, base8 & 0xFF)

    xds = t.htotal - t.hsync_start
    xde = xds + t.width
    yds = t.vtotal - t.vsync_start
    yde = yds + t.height

    _set_reg_lfsr16(buf, 0x01, xds)
    _set_reg_lfsr16(buf, 0x03, xde)
    _set_reg_lfsr16(buf, 0x05, yds)
    _set_reg_lfsr16(buf, 0x07, yde)
    _set_reg_lfsr16(buf, 0x09, t.htotal - 1)
    _set_reg_lfsr16(buf, 0x0B, 1)
    _set_reg_lfsr16(buf, 0x0D, t.hsync_end - t.hsync_start + 1)
    _set_reg_16(buf, 0x0F, t.width)
    _set_reg_lfsr16(buf, 0x11, t.vtotal - 1)
    _set_reg_lfsr16(buf, 0x13, 0)
    _set_reg_lfsr16(buf, 0x15, t.vsync_end - t.vsync_start)
    _set_reg_16(buf, 0x17, t.height)
    _set_reg_16_le(buf, 0x1B, t.pclk_khz // 5)
    _set_reg(buf, 0x1F, 0x00)  # Unblank
    _set_reg(buf, 0xFF, 0xFF)  # Commit
    buf.extend((0xAF, 0xA0))
    return bytes(buf)


def _build_blank_packet(blank: bool) -> bytes:
    buf = bytearray()
    _set_reg(buf, 0xFF, 0x00)
    _set_reg(buf, 0x1F, 0x04 if blank else 0x00)
    _set_reg(buf, 0xFF, 0xFF)
    buf.extend((0xAF, 0xA0))
    return bytes(buf)


class DL1x5Driver(DisplayDriver):
    """Pure-userspace DisplayLink DL-1x5 driver over libusb-1.0."""

    def __init__(self, vid: int, pid: int, enc_lib_path: Path):
        self._vid = vid
        self._pid = pid
        self._profile = KNOWN_PROFILES.get(
            (vid, pid),
            DisplayProfile(
                name=f"DisplayLink DL-1x5 ({vid:04x}:{pid:04x})",
                vid=vid,
                pid=pid,
                timings=MIMO_VUE_HD_TIMINGS,
                hid_brightness_interface=1,
                max_brightness=4,
            ),
        )
        self._timings = self._profile.timings
        self._lock = threading.Lock()
        self._connected = False
        self._blanked = False
        self._brightness = self._profile.max_brightness
        self._hid_claimed = False
        self._last_open_warn = False
        self._ctx = ctypes.c_void_p()
        self._handle = None

        self._enc = ctypes.CDLL(str(enc_lib_path))
        self._enc.udl_diff_encode.argtypes = [
            ctypes.c_void_p, ctypes.c_void_p,
            ctypes.c_int, ctypes.c_int, ctypes.c_int,
            ctypes.c_void_p, ctypes.c_size_t,
        ]
        self._enc.udl_diff_encode.restype = ctypes.c_size_t

        lib_path = ctypes.util.find_library("usb-1.0")
        if not lib_path:
            raise RuntimeError("libusb-1.0 shared library not found")
        self._libusb = ctypes.CDLL(lib_path)
        self._setup_libusb_signatures()

        self._fb_bytes = self._timings.width * self._timings.height * 2
        self._prev_buf = (ctypes.c_uint8 * self._fb_bytes)()
        self._out_cap = 256 * 1024
        self._out_buf = (ctypes.c_uint8 * self._out_cap)()
        self.force_full_redraw()

    def _setup_libusb_signatures(self) -> None:
        u = self._libusb
        u.libusb_init.argtypes = [ctypes.POINTER(ctypes.c_void_p)]
        u.libusb_open_device_with_vid_pid.argtypes = [
            ctypes.c_void_p, ctypes.c_uint16, ctypes.c_uint16
        ]
        u.libusb_open_device_with_vid_pid.restype = ctypes.c_void_p
        u.libusb_kernel_driver_active.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_detach_kernel_driver.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_claim_interface.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_release_interface.argtypes = [ctypes.c_void_p, ctypes.c_int]
        u.libusb_control_transfer.argtypes = [
            ctypes.c_void_p, ctypes.c_uint8, ctypes.c_uint8,
            ctypes.c_uint16, ctypes.c_uint16, ctypes.c_char_p,
            ctypes.c_uint16, ctypes.c_uint,
        ]
        u.libusb_bulk_transfer.argtypes = [
            ctypes.c_void_p, ctypes.c_uint8, ctypes.c_void_p,
            ctypes.c_int, ctypes.POINTER(ctypes.c_int), ctypes.c_uint,
        ]
        u.libusb_close.argtypes = [ctypes.c_void_p]
        u.libusb_exit.argtypes = [ctypes.c_void_p]

    @property
    def name(self) -> str:
        return self._profile.name

    @property
    def width(self) -> int:
        return self._timings.width

    @property
    def height(self) -> int:
        return self._timings.height

    @property
    def connected(self) -> bool:
        return self._connected

    @property
    def blanked(self) -> bool:
        return self._blanked

    @property
    def brightness(self) -> int:
        return self._brightness

    @property
    def max_brightness(self) -> int:
        return self._profile.max_brightness

    def _read_edid_usb(self) -> bytes | None:
        """Attempt to read 128-byte EDID over DL-1x5 vendor control transfer 0x02."""
        edid = bytearray(128)
        rx = ctypes.create_string_buffer(2)
        for i in range(128):
            rc = self._libusb.libusb_control_transfer(
                self._handle, 0xC0, 0x02, i << 8, 0xA1, rx, 2, 500
            )
            if rc < 2:
                return None
            edid[i] = rx.raw[1]
        return bytes(edid)

    def _send_bulk_locked(self, data, length: int, timeout_ms: int = 2000) -> int:
        transferred = ctypes.c_int(0)
        return self._libusb.libusb_bulk_transfer(
            self._handle, EP_OUT, data, length, ctypes.byref(transferred), timeout_ms
        )

    def open(self) -> bool:
        with self._lock:
            self._close_locked()
            if self._libusb.libusb_init(ctypes.byref(self._ctx)) != 0:
                return False

            handle = self._libusb.libusb_open_device_with_vid_pid(
                self._ctx, self._vid, self._pid
            )
            if not handle:
                if not self._last_open_warn:
                    LOG.info(
                        "Waiting for USB display %04x:%04x (not connected or permission denied)",
                        self._vid, self._pid,
                    )
                    self._last_open_warn = True
                self._libusb.libusb_exit(self._ctx)
                self._ctx = ctypes.c_void_p()
                return False
            self._last_open_warn = False
            self._handle = handle

            if self._libusb.libusb_kernel_driver_active(handle, 0) == 1:
                rc = self._libusb.libusb_detach_kernel_driver(handle, 0)
                if rc != 0:
                    LOG.error("Failed to detach kernel driver on interface 0: rc=%d", rc)
                    self._close_locked()
                    return False
                LOG.info("Detached kernel driver from interface 0")

            if self._libusb.libusb_claim_interface(handle, 0) != 0:
                LOG.error("Failed to claim USB interface 0")
                self._close_locked()
                return False

            # If unknown VID:PID, try reading EDID dynamically
            if (self._vid, self._pid) not in KNOWN_PROFILES:
                edid = self._read_edid_usb()
                if edid:
                    parsed = _parse_edid_dtd(edid)
                    if parsed:
                        self._timings = parsed
                        self._fb_bytes = parsed.width * parsed.height * 2
                        self._prev_buf = (ctypes.c_uint8 * self._fb_bytes)()
                        LOG.info("Detected EDID mode %dx%d @ %d kHz",
                                 parsed.width, parsed.height, parsed.pclk_khz)

            rc = self._libusb.libusb_control_transfer(
                handle, 0x40, 0x12, 0x0000, 0x0000,
                STD_CHANNEL_KEY, len(STD_CHANNEL_KEY), 1000,
            )
            if rc < 0:
                LOG.error("Channel select failed: rc=%d", rc)
                self._close_locked()
                return False

            modeset = _build_modeset_packet(self._timings)
            if self._send_bulk_locked(modeset, len(modeset), 2000) != 0:
                LOG.error("Modeset transfer failed")
                self._close_locked()
                return False

            # Optional HID brightness interface
            hid_if = self._profile.hid_brightness_interface
            if hid_if is not None:
                if self._libusb.libusb_kernel_driver_active(handle, hid_if) == 1:
                    self._libusb.libusb_detach_kernel_driver(handle, hid_if)
                if self._libusb.libusb_claim_interface(handle, hid_if) == 0:
                    self._hid_claimed = True
                    LOG.info("Claimed HID Monitor Control (interface %d)", hid_if)

            self._connected = True
            self._blanked = False
            ctypes.memset(self._prev_buf, 0xAA, self._fb_bytes)
            LOG.info("Connected %s (%dx%d@60Hz)", self.name, self.width, self.height)
            return True

    def _close_locked(self) -> None:
        self._connected = False
        if self._handle:
            if self._hid_claimed and self._profile.hid_brightness_interface is not None:
                self._libusb.libusb_release_interface(
                    self._handle, self._profile.hid_brightness_interface
                )
                self._hid_claimed = False
            try:
                self._libusb.libusb_release_interface(self._handle, 0)
            except Exception:
                pass
            self._libusb.libusb_close(self._handle)
            self._handle = None
        if self._ctx:
            self._libusb.libusb_exit(self._ctx)
            self._ctx = ctypes.c_void_p()

    def close(self) -> None:
        with self._lock:
            self._close_locked()

    def set_blank(self, blank: bool) -> bool:
        with self._lock:
            if not self._connected:
                return False
            pkt = _build_blank_packet(blank)
            rc = self._send_bulk_locked(pkt, len(pkt), 2000)
            if rc != 0:
                LOG.warning("Blank transfer failed (rc=%d); marking disconnected", rc)
                self._close_locked()
                return False
            self._blanked = blank
            LOG.info("Display hardware blank -> %s", "OFF" if blank else "ON")
            return True

    def set_brightness(self, level: int) -> bool:
        level = max(0, min(self.max_brightness, int(level)))
        with self._lock:
            if not self._connected or not self._hid_claimed:
                return False
            hid_if = self._profile.hid_brightness_interface
            payload = bytes([level])
            rc = self._libusb.libusb_control_transfer(
                self._handle, 0x21, 0x09, 0x0300, hid_if, payload, len(payload), 1000
            )
            if rc < 0:
                LOG.warning("HID brightness transfer failed: rc=%d", rc)
                return False
            self._brightness = level
            LOG.info("Display HID brightness -> %d/%d", level, self.max_brightness)
            return True

    def force_full_redraw(self) -> None:
        with self._lock:
            ctypes.memset(self._prev_buf, 0xAA, self._fb_bytes)

    def push_frame(self, curr_ptr: int, swap_bytes: int) -> bool:
        with self._lock:
            if not self._connected or self._blanked:
                return self._connected
            while True:
                nbytes = self._enc.udl_diff_encode(
                    self._prev_buf, curr_ptr,
                    self._timings.width, self._timings.height, swap_bytes,
                    self._out_buf, self._out_cap,
                )
                if nbytes == 0:
                    return True
                rc = self._send_bulk_locked(self._out_buf, nbytes, 2000)
                if rc != 0:
                    LOG.warning("USB bulk transfer failed (rc=%d); will reconnect", rc)
                    self._close_locked()
                    return False
                if nbytes < self._out_cap - 1024:
                    return True
