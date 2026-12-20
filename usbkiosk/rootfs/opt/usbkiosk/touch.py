"""Hotplug-aware touchscreen forwarder into Xvfb via XTest.

Tries Linux evdev (/dev/input/event*) first; if blocked by container cgroups
(e.g. HAOS with Protection Mode enabled), automatically falls back to reading
the USB HID touchscreen directly via libusb-1.0.
"""
from __future__ import annotations

import ctypes
import ctypes.util
import fcntl
import logging
import os
import re
import select
import struct
import threading
import time
from pathlib import Path
from typing import Callable

from drivers.base import DisplayDriver
from usb_hid_touch import DEFAULT_TOUCH_DEVICES, UsbHidTouchDevice

LOG = logging.getLogger("usbkiosk.touch")

EVIOCGABS_BASE = 0x80184540
EVIOCGRAB = 0x40044590
ABS_X, ABS_Y = 0x00, 0x01
ABS_MT_X, ABS_MT_Y = 0x35, 0x36
EV_SYN, EV_KEY, EV_ABS = 0x00, 0x01, 0x03
BTN_TOUCH = 0x14A


def find_touch_event_device() -> tuple[str, str, int | None, int | None] | None:
    """Find SiS HID Touch Controller first, else any multitouch / BTN_TOUCH device.

    Returns (event_path, name, vid, pid) or None.
    """
    try:
        text = Path("/proc/bus/input/devices").read_text()
    except OSError:
        return None

    fallback = None
    for block in text.split("\n\n"):
        m = re.search(r"Handlers=.*\b(event\d+)\b", block)
        if not m:
            continue
        nm = re.search(r'N: Name="([^"]+)"', block)
        dev_name = nm.group(1) if nm else "unknown"
        vm = re.search(r"Vendor=([0-9a-fA-F]{4})\s+Product=([0-9a-fA-F]{4})", block)
        vid = int(vm.group(1), 16) if vm else None
        pid = int(vm.group(2), 16) if vm else None
        path = f"/dev/input/{m.group(1)}"
        if "SiS HID Touch" in block or (vid == 0x266E and pid == 0x0110):
            return path, dev_name, vid, pid
        if fallback is None and "vc4-hdmi" not in dev_name and ("Touch" in block or "PROP=2" in block):
            fallback = (path, dev_name, vid, pid)
    return fallback


class TouchForwarder:
    def __init__(
        self,
        display_num: str,
        driver: DisplayDriver,
        stop_event: threading.Event,
        on_activity: Callable[[], None],
        on_wake: Callable[[], None],
    ):
        self._display_num = display_num
        self._driver = driver
        self._stop = stop_event
        self._on_activity = on_activity
        self._on_wake = on_wake
        self._thread = threading.Thread(target=self._run, daemon=True)

    def start(self) -> None:
        self._thread.start()

    def _run(self) -> None:
        x11 = ctypes.CDLL(ctypes.util.find_library("X11"))
        xtst = ctypes.CDLL(ctypes.util.find_library("Xtst"))
        x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
        x11.XOpenDisplay.restype = ctypes.c_void_p
        x11.XFlush.argtypes = [ctypes.c_void_p]
        x11.XCloseDisplay.argtypes = [ctypes.c_void_p]
        xtst.XTestFakeMotionEvent.argtypes = [
            ctypes.c_void_p, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_ulong
        ]
        xtst.XTestFakeButtonEvent.argtypes = [
            ctypes.c_void_p, ctypes.c_uint, ctypes.c_int, ctypes.c_ulong
        ]

        dpy = None
        while not self._stop.is_set() and not dpy:
            dpy = x11.XOpenDisplay(self._display_num.encode())
            if not dpy:
                time.sleep(0.2)
        if not dpy:
            return

        try:
            last_err = None
            while not self._stop.is_set():
                found = find_touch_event_device()
                usb_candidates: list[tuple[int, int]] = []

                if found:
                    dev_path, dev_name, vid, pid = found
                    if vid is not None and pid is not None:
                        usb_candidates.append((vid, pid))
                    if os.path.exists(dev_path):
                        err = self._serve_evdev(dev_path, dev_name, dpy, x11, xtst)
                        if err is None:
                            last_err = None
                            if not self._stop.is_set():
                                time.sleep(1.0)
                            continue
                        if err != last_err:
                            LOG.info(
                                "Cannot open %s (%s): %s — trying pure-userspace libusb HID touch",
                                dev_path, dev_name, err,
                            )
                            last_err = err

                for pair in DEFAULT_TOUCH_DEVICES:
                    if pair not in usb_candidates:
                        usb_candidates.append(pair)

                served_usb = False
                for vid, pid in usb_candidates:
                    if self._stop.is_set():
                        break
                    if self._serve_usb_hid(vid, pid, dpy, x11, xtst):
                        served_usb = True
                        last_err = None
                        break

                if not self._stop.is_set():
                    time.sleep(1.0 if served_usb else 3.0)
        finally:
            x11.XCloseDisplay(dpy)

    def _serve_usb_hid(self, vid: int, pid: int, dpy, x11, xtst) -> bool:
        dev = UsbHidTouchDevice(vid, pid)
        if not dev.open():
            return False

        try:
            layout = dev.layout
            assert layout is not None
            min_x = layout.x.logical_min
            max_x = layout.x.logical_max if layout.x.logical_max > min_x else 4095
            min_y = layout.y.logical_min
            max_y = layout.y.logical_max if layout.y.logical_max > min_y else 4095

            touch_down = False
            swallow_until_up = False

            while not self._stop.is_set():
                try:
                    ev = dev.read_event(timeout_ms=200)
                except OSError as e:
                    LOG.warning("USB HID touch %04x:%04x disconnected: %s", vid, pid, e)
                    break
                if ev is None:
                    continue

                tip, raw_x, raw_y = ev
                self._on_activity()
                w = self._driver.width
                h = self._driver.height
                cur_x = max(0, min(w - 1, int((raw_x - min_x) * (w - 1) / (max_x - min_x))))
                cur_y = max(0, min(h - 1, int((raw_y - min_y) * (h - 1) / (max_y - min_y))))

                if self._driver.blanked:
                    if tip:
                        self._on_wake()
                        swallow_until_up = True
                    continue

                if swallow_until_up:
                    if not tip:
                        swallow_until_up = False
                    continue

                xtst.XTestFakeMotionEvent(dpy, -1, cur_x, cur_y, 0)
                if tip != touch_down:
                    touch_down = tip
                    xtst.XTestFakeButtonEvent(dpy, 1, 1 if touch_down else 0, 0)
                x11.XFlush(dpy)
        finally:
            dev.close()
        return True

    def _serve_evdev(self, dev_path: str, dev_name: str, dpy, x11, xtst) -> str | None:
        try:
            fd = os.open(dev_path, os.O_RDONLY | os.O_NONBLOCK)
        except OSError as e:
            return str(e)

        try:
            try:
                fcntl.ioctl(fd, EVIOCGRAB, 1)
                LOG.info("Grabbed touch device %s (%s) exclusively", dev_path, dev_name)
            except OSError as e:
                LOG.warning("EVIOCGRAB failed on %s (%s); continuing", dev_path, e)

            def get_abs_range(axis: int) -> tuple[int, int]:
                buf = bytearray(24)
                fcntl.ioctl(fd, EVIOCGABS_BASE + axis, buf)
                _, mn, mx, _, _, _ = struct.unpack("6i", buf)
                return mn, mx

            try:
                min_x, max_x = get_abs_range(ABS_X)
                min_y, max_y = get_abs_range(ABS_Y)
            except OSError:
                min_x, max_x = get_abs_range(ABS_MT_X)
                min_y, max_y = get_abs_range(ABS_MT_Y)
            if max_x <= min_x:
                min_x, max_x = 0, 4095
            if max_y <= min_y:
                min_y, max_y = 0, 4095
            LOG.info("Touch axes X=[%d..%d], Y=[%d..%d]", min_x, max_x, min_y, max_y)

            ev_fmt = struct.Struct("llHHi")
            cur_x, cur_y = self._driver.width // 2, self._driver.height // 2
            touch_down = False
            pending_down = None
            moved = False
            swallow_until_up = False

            while not self._stop.is_set():
                r, _, _ = select.select([fd], [], [], 0.2)
                if not r:
                    continue
                try:
                    data = os.read(fd, ev_fmt.size * 32)
                except BlockingIOError:
                    continue
                except OSError as e:
                    LOG.warning("Touch device %s disconnected: %s", dev_path, e)
                    break

                if not data:
                    break

                self._on_activity()
                w = self._driver.width
                h = self._driver.height

                for off in range(0, len(data) - ev_fmt.size + 1, ev_fmt.size):
                    _, _, etype, code, val = ev_fmt.unpack_from(data, off)
                    if etype == EV_ABS:
                        if code in (ABS_X, ABS_MT_X):
                            cur_x = max(0, min(w - 1, int((val - min_x) * (w - 1) / (max_x - min_x))))
                            moved = True
                        elif code in (ABS_Y, ABS_MT_Y):
                            cur_y = max(0, min(h - 1, int((val - min_y) * (h - 1) / (max_y - min_y))))
                            moved = True
                    elif etype == EV_KEY and code == BTN_TOUCH:
                        pending_down = (val != 0)
                    elif etype == EV_SYN and code == 0:
                        if self._driver.blanked:
                            if pending_down is True:
                                self._on_wake()
                                swallow_until_up = True
                            pending_down = None
                            moved = False
                            continue

                        if swallow_until_up:
                            if pending_down is False:
                                swallow_until_up = False
                            pending_down = None
                            moved = False
                            continue

                        if moved:
                            xtst.XTestFakeMotionEvent(dpy, -1, cur_x, cur_y, 0)
                            moved = False
                        if pending_down is not None and pending_down != touch_down:
                            touch_down = pending_down
                            xtst.XTestFakeButtonEvent(dpy, 1, 1 if touch_down else 0, 0)
                        pending_down = None
                        x11.XFlush(dpy)
        finally:
            try:
                fcntl.ioctl(fd, EVIOCGRAB, 0)
            except OSError:
                pass
            os.close(fd)
        return None
