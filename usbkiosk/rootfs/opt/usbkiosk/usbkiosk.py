#!/usr/bin/env python3
"""
Home Assistant OS Add-on: Pure-userspace USB Kiosk (DisplayLink DL-1x5 & extensible drivers).
Zero kernel drivers required.
"""
from __future__ import annotations

import ctypes
import json
import logging
import mmap
import os
import shutil
import signal
import struct
import subprocess
import sys
import threading
import time
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

from drivers import create_display_driver
from drivers.base import DisplayDriver
from mqtt_bridge import MqttBridge
from touch import TouchForwarder

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(levelname)s] %(name)s: %(message)s",
    stream=sys.stdout,
)
LOG = logging.getLogger("usbkiosk")

HERE = Path(__file__).resolve().parent
DISPLAY_NUM = ":99"
CDP_PORT = 9222
FB_DIR = Path("/tmp/xvfb_usbkiosk")
DATA_DIR = Path(os.environ.get("KIOSK_DATA_DIR", "/data"))
OPTIONS_PATH = Path(os.environ.get("KIOSK_OPTIONS_PATH", "/data/options.json"))


def load_options() -> dict[str, Any]:
    defaults: dict[str, Any] = {
        "url": "http://homeassistant.local:8123",
        "ha_token": "",
        "display_driver": "auto",
        "usb_vid": "17e9",
        "usb_pid": "416d",
        "brightness": 1,
        "invert_brightness": False,
        "idle_dim_seconds": 60,
        "idle_dim_brightness": 4,
        "idle_blank_seconds": 300,
        "dark_mode": True,
        "hide_cursor": True,
        "fps": 20,
        "zoom": 1.0,
        "api_port": 8765,
        "mqtt_enabled": True,
        "mqtt_host": "",
        "mqtt_port": 1883,
        "mqtt_username": "",
        "mqtt_password": "",
        "mqtt_prefix": "homeassistant",
        "device_name": "USB Kiosk Display",
    }
    if OPTIONS_PATH.exists():
        try:
            loaded = json.loads(OPTIONS_PATH.read_text())
            defaults.update({k: v for k, v in loaded.items() if v is not None})
            LOG.info("Loaded options from %s", OPTIONS_PATH)
        except Exception as e:
            LOG.warning("Failed to parse %s: %s (using defaults)", OPTIONS_PATH, e)
    return defaults


def find_chromium_binary() -> str:
    for name in ("chromium", "chromium-browser", "google-chrome"):
        path = shutil.which(name)
        if path:
            return path
    raise RuntimeError("No Chromium binary found in PATH")


class ChromiumController:
    """Manages the Chromium kiosk process and supports live URL/reload via CDP."""

    def __init__(
        self,
        width: int,
        height: int,
        zoom: float,
        initial_url: str,
        ha_token: str = "",
        dark_mode: bool = True,
    ):
        self._width = width
        self._height = height
        self._zoom = zoom
        self._url = initial_url
        self._ha_token = ha_token.strip()
        self._dark_mode = dark_mode
        self._proc: subprocess.Popen | None = None
        self._lock = threading.Lock()

    @property
    def url(self) -> str:
        return self._url

    def start(self) -> None:
        with self._lock:
            self._start_locked()

    def _start_locked(self) -> None:
        profile_dir = DATA_DIR / "chrome-profile"
        profile_dir.mkdir(parents=True, exist_ok=True)
        # Remove stale lock files left by hard container restarts
        for lock_name in ("SingletonLock", "SingletonCookie", "SingletonSocket"):
            lp = profile_dir / lock_name
            if lp.exists() or lp.is_symlink():
                try:
                    lp.unlink()
                except OSError:
                    pass

        chrome_bin = find_chromium_binary()
        cmd = [
            chrome_bin,
            f"--user-data-dir={profile_dir}",
            "--kiosk",
            "--no-sandbox",
            "--disable-dev-shm-usage",
            "--disable-gpu",
            "--noerrdialogs",
            "--disable-infobars",
            "--disable-session-crashed-bubble",
            "--no-first-run",
            "--autoplay-policy=no-user-gesture-required",
            f"--force-device-scale-factor={self._zoom}",
            f"--window-size={self._width},{self._height}",
            "--window-position=0,0",
            f"--remote-debugging-port={CDP_PORT}",
        ]
        if self._dark_mode:
            cmd.extend(["--force-dark-mode", "--enable-features=WebUIDarkMode"])
        cmd.append(self._url)
        env = os.environ.copy()
        env["DISPLAY"] = DISPLAY_NUM
        self._proc = subprocess.Popen(
            cmd, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL
        )
        LOG.info("Started Chromium (%s) -> %s", chrome_bin, self._url)

    def ensure_alive(self) -> None:
        with self._lock:
            if self._proc and self._proc.poll() is not None:
                LOG.warning("Chromium exited (code=%s); restarting", self._proc.returncode)
                self._start_locked()

    def _get_active_page(self) -> dict[str, Any] | None:
        with urllib.request.urlopen(f"http://127.0.0.1:{CDP_PORT}/json", timeout=2) as r:
            targets = json.loads(r.read().decode())
        for t in targets:
            if t.get("type") == "page" and t.get("webSocketDebuggerUrl"):
                return t
        return None

    def _cdp_send(self, method: str, params: dict[str, Any] | None = None) -> dict[str, Any] | None:
        """Send a single Chrome DevTools Protocol command to the active page tab."""
        try:
            target = self._get_active_page()
            if not target:
                return None
            import websocket
            ws = websocket.create_connection(target["webSocketDebuggerUrl"], timeout=3)
            try:
                ws.send(json.dumps({"id": 1, "method": method, "params": params or {}}))
                raw = ws.recv()
                return json.loads(raw) if raw else {}
            finally:
                ws.close()
        except Exception as e:
            LOG.warning("CDP %s failed: %s", method, e)
            return None

    def apply_color_scheme(self, wait_seconds: float = 10.0) -> bool:
        """Set Chromium prefers-color-scheme media emulation via CDP."""
        scheme = "dark" if self._dark_mode else "light"
        deadline = time.monotonic() + wait_seconds
        while time.monotonic() < deadline:
            try:
                if self._get_active_page():
                    res = self._cdp_send(
                        "Emulation.setEmulatedMedia",
                        {"features": [{"name": "prefers-color-scheme", "value": scheme}]},
                    )
                    if res is not None:
                        LOG.info("Applied prefers-color-scheme: %s", scheme)
                        return True
            except Exception:
                pass
            time.sleep(0.5)
        return False

    def inject_ha_token(self, wait_seconds: float = 15.0) -> bool:
        """Inject Long-Lived Access Token into localStorage.hassTokens via CDP."""
        if not self._ha_token:
            return False
        parsed = urllib.parse.urlparse(self._url)
        if not parsed.scheme or not parsed.netloc:
            return False
        origin = f"{parsed.scheme}://{parsed.netloc}"

        deadline = time.monotonic() + wait_seconds
        target = None
        while time.monotonic() < deadline:
            try:
                t = self._get_active_page()
                if t and str(t.get("url", "")).startswith(origin):
                    target = t
                    break
            except Exception:
                pass
            time.sleep(0.5)

        if not target:
            LOG.warning("Timed out waiting for Chromium page on %s to inject ha_token", origin)
            return False

        # Check if hassTokens already has our token and we're not on /auth/
        cur_url = str(target.get("url", ""))
        check_js = "localStorage.getItem('hassTokens') || ''"
        existing = self._cdp_send("Runtime.evaluate", {"expression": check_js, "returnByValue": True})
        existing_val = ""
        if isinstance(existing, dict):
            existing_val = str(existing.get("result", {}).get("result", {}).get("value", "") or "")
        if self._ha_token in existing_val and "/auth/" not in cur_url:
            LOG.info("ha_token already present in localStorage; skipping reload")
            return True

        token_obj = {
            "hassUrl": origin,
            "clientId": f"{origin}/",
            "expires": 18000000000000,
            "refresh_token": "",
            "access_token": self._ha_token,
            "token_type": "Bearer",
            "expires_in": 1800000000,
        }
        js = f"localStorage.setItem('hassTokens', {json.dumps(json.dumps(token_obj))}); 'ok';"
        res = self._cdp_send("Runtime.evaluate", {"expression": js, "returnByValue": True})
        if res is None:
            return False
        LOG.info("Injected ha_token into localStorage for %s", origin)
        self._cdp_send("Page.navigate", {"url": self._url})
        return True

    def check_auth_redirect(self) -> None:
        """If HA redirected to /auth/authorize while ha_token is set, re-inject and return."""
        if not self._ha_token:
            return
        try:
            target = self._get_active_page()
            if target and "/auth/authorize" in str(target.get("url", "")):
                LOG.info("Detected /auth/authorize redirect; re-injecting ha_token")
                self.inject_ha_token(wait_seconds=3.0)
        except Exception:
            pass

    def navigate(self, new_url: str) -> bool:
        with self._lock:
            self._url = new_url
            if self._cdp_send("Page.navigate", {"url": new_url}) is not None:
                LOG.info("Navigated Chromium to %s", new_url)
                return True
            # Fallback: restart Chromium with the new URL
            LOG.info("Restarting Chromium to load %s", new_url)
            self._stop_locked()
            self._start_locked()
            return True

    def reload(self) -> bool:
        with self._lock:
            if self._cdp_send("Page.reload", {"ignoreCache": True}) is not None:
                LOG.info("Reloaded Chromium page")
                return True
            self._stop_locked()
            self._start_locked()
            return True

    def _stop_locked(self) -> None:
        if self._proc:
            self._proc.terminate()
            try:
                self._proc.wait(timeout=4)
            except subprocess.TimeoutExpired:
                self._proc.kill()
            self._proc = None

    def stop(self) -> None:
        with self._lock:
            self._stop_locked()


class KioskApp:
    def __init__(self, opts: dict[str, Any]):
        self.opts = opts
        self.stop_event = threading.Event()
        self.last_activity = time.monotonic()
        self.start_time = time.monotonic()

        vid = int(str(opts["usb_vid"]), 16)
        pid = int(str(opts["usb_pid"]), 16)
        self.driver: DisplayDriver = create_display_driver(
            opts["display_driver"], vid, pid, HERE / "libudl_enc.so"
        )
        self.chromium = ChromiumController(
            self.driver.width,
            self.driver.height,
            float(opts["zoom"]),
            str(opts["url"]),
            ha_token=str(opts.get("ha_token") or ""),
            dark_mode=bool(opts.get("dark_mode", True)),
        )
        self.mqtt: MqttBridge | None = None
        self.http_srv: ThreadingHTTPServer | None = None
        self.xvfb_proc: subprocess.Popen | None = None
        self.unclutter_proc: subprocess.Popen | None = None
        self.invert_brightness = bool(opts.get("invert_brightness", False))
        self.desired_brightness = int(opts["brightness"])
        self.idle_dim_brightness = int(opts.get("idle_dim_brightness", 4))
        self.dimmed = False

    def _to_hw_brightness(self, logical_level: int) -> int:
        clamped = max(0, min(self.driver.max_brightness, int(logical_level)))
        if self.invert_brightness:
            return self.driver.max_brightness - clamped
        return clamped

    def _from_hw_brightness(self, hw_level: int) -> int:
        clamped = max(0, min(self.driver.max_brightness, int(hw_level)))
        if self.invert_brightness:
            return self.driver.max_brightness - clamped
        return clamped

    def _publish_state(self) -> None:
        if self.mqtt:
            self.mqtt.publish_state(
                connected=self.driver.connected,
                blanked=self.driver.blanked,
                brightness=self._from_hw_brightness(self.driver.brightness),
                url=self.chromium.url,
            )

    def record_activity(self) -> None:
        self.last_activity = time.monotonic()
        if self.dimmed:
            self.dimmed = False
            if self.driver.connected and not self.driver.blanked:
                self.driver.set_brightness(self._to_hw_brightness(self.desired_brightness))
                self._publish_state()

    def set_blank(self, blank: bool) -> bool:
        if not blank:
            self.dimmed = False
            self.last_activity = time.monotonic()
        ok = self.driver.set_blank(blank)
        if ok and not blank:
            self.driver.set_brightness(self._to_hw_brightness(self.desired_brightness))
        self._publish_state()
        return ok

    def set_brightness(self, level: int) -> bool:
        self.desired_brightness = max(0, min(self.driver.max_brightness, int(level)))
        self.dimmed = False
        self.last_activity = time.monotonic()
        ok = self.driver.set_brightness(self._to_hw_brightness(self.desired_brightness))
        self._publish_state()
        return ok

    def set_url(self, url: str) -> bool:
        self.record_activity()
        if self.driver.blanked:
            self.driver.set_blank(False)
        ok = self.chromium.navigate(url)
        self._publish_state()
        return ok

    def reload_page(self) -> bool:
        self.record_activity()
        ok = self.chromium.reload()
        return ok

    def _start_http(self) -> None:
        app = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, fmt, *args):
                pass

            def _json(self, code: int, obj: dict[str, Any]):
                raw = json.dumps(obj).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self):
                if self.path == "/api/status":
                    self._json(200, {
                        "ok": True,
                        "display": app.driver.name,
                        "connected": app.driver.connected,
                        "blanked": app.driver.blanked,
                        "dimmed": app.dimmed,
                        "brightness": app._from_hw_brightness(app.driver.brightness),
                        "max_brightness": app.driver.max_brightness,
                        "url": app.chromium.url,
                        "idle_seconds": int(time.monotonic() - app.last_activity),
                        "uptime_seconds": int(time.monotonic() - app.start_time),
                    })
                else:
                    self.send_error(404)

            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                try:
                    body = json.loads(self.rfile.read(length) or b"{}")
                except json.JSONDecodeError:
                    self._json(400, {"ok": False, "error": "invalid json"})
                    return

                if self.path == "/api/brightness":
                    ok = app.set_brightness(int(body.get("level", app.desired_brightness)))
                    self._json(
                        200 if ok else 503,
                        {"ok": ok, "brightness": app._from_hw_brightness(app.driver.brightness)},
                    )
                elif self.path == "/api/blank":
                    ok = app.set_blank(bool(body.get("blank", True)))
                    self._json(200 if ok else 503, {"ok": ok, "blanked": app.driver.blanked})
                elif self.path == "/api/url":
                    new_url = str(body.get("url", "")).strip()
                    if not new_url:
                        self._json(400, {"ok": False, "error": "missing url"})
                        return
                    ok = app.set_url(new_url)
                    self._json(200 if ok else 500, {"ok": ok, "url": app.chromium.url})
                elif self.path == "/api/reload":
                    ok = app.reload_page()
                    self._json(200 if ok else 500, {"ok": ok})
                else:
                    self.send_error(404)

        port = int(self.opts["api_port"])
        self.http_srv = ThreadingHTTPServer(("0.0.0.0", port), Handler)
        threading.Thread(target=self.http_srv.serve_forever, daemon=True).start()
        LOG.info("REST API listening on 0.0.0.0:%d", port)

    def _start_xvfb(self) -> tuple[int, mmap.mmap, int, int]:
        FB_DIR.mkdir(parents=True, exist_ok=True)
        fb_file = FB_DIR / "Xvfb_screen0"
        if fb_file.exists():
            fb_file.unlink()

        self.xvfb_proc = subprocess.Popen(
            [
                "Xvfb", DISPLAY_NUM,
                "-screen", "0", f"{self.driver.width}x{self.driver.height}x16",
                "-fbdir", str(FB_DIR), "-ac", "-nolisten", "tcp",
            ],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        expected_fb = self.driver.width * self.driver.height * 2
        for _ in range(50):
            if fb_file.exists() and fb_file.stat().st_size >= expected_fb:
                break
            time.sleep(0.1)
        else:
            raise RuntimeError("Xvfb framebuffer did not initialize in time")

        fb_fd = os.open(str(fb_file), os.O_RDWR)
        fb_size = os.fstat(fb_fd).st_size
        fb_mm = mmap.mmap(fb_fd, fb_size, access=mmap.ACCESS_WRITE)
        hdr_size = struct.unpack_from(">I", fb_mm, 0)[0]
        byte_order = struct.unpack_from(">I", fb_mm, 28)[0]
        ncolors = struct.unpack_from(">I", fb_mm, 76)[0]
        pixel_offset = hdr_size + ncolors * 12
        if fb_size - pixel_offset != expected_fb:
            pixel_offset = fb_size - expected_fb
        swap_bytes = 1 if byte_order == 0 else 0
        LOG.info("Xvfb ready (%dx%dx16, swap_bytes=%d)", self.driver.width, self.driver.height, swap_bytes)
        return fb_fd, fb_mm, pixel_offset, swap_bytes

    def run(self) -> int:
        def _sig(_s, _f):
            self.stop_event.set()

        signal.signal(signal.SIGINT, _sig)
        signal.signal(signal.SIGTERM, _sig)

        fb_fd = -1
        fb_mm = None
        try:
            # Start MQTT Discovery if enabled
            if self.opts.get("mqtt_enabled", True):
                self.mqtt = MqttBridge(
                    host=str(self.opts.get("mqtt_host") or ""),
                    port=int(self.opts.get("mqtt_port") or 1883),
                    username=str(self.opts.get("mqtt_username") or ""),
                    password=str(self.opts.get("mqtt_password") or ""),
                    discovery_prefix=str(self.opts.get("mqtt_prefix") or "homeassistant"),
                    device_name=str(self.opts.get("device_name") or "USB Kiosk Display"),
                    model_name=self.driver.name,
                    max_brightness=self.driver.max_brightness,
                    on_set_screen=lambda on: self.set_blank(not on),
                    on_set_brightness=self.set_brightness,
                    on_set_url=self.set_url,
                    on_reload=self.reload_page,
                )
                self.mqtt.start()

            self._start_http()
            fb_fd, fb_mm, pixel_offset, swap_bytes = self._start_xvfb()
            curr_ptr = ctypes.addressof(ctypes.c_char.from_buffer(fb_mm)) + pixel_offset

            if self.opts.get("hide_cursor", True) and shutil.which("unclutter"):
                self.unclutter_proc = subprocess.Popen(
                    ["unclutter", "-display", DISPLAY_NUM, "-idle", "0", "-root"],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                )
                LOG.info("Cursor hiding enabled (unclutter)")

            touch = TouchForwarder(
                DISPLAY_NUM,
                self.driver,
                self.stop_event,
                on_activity=self.record_activity,
                on_wake=lambda: self.set_blank(False),
            )
            touch.start()
            self.chromium.start()

            def _init_browser_features():
                if self.opts.get("ha_token"):
                    self.chromium.inject_ha_token()
                self.chromium.apply_color_scheme()

            threading.Thread(target=_init_browser_features, daemon=True).start()

            frame_interval = 1.0 / max(1, min(30, int(self.opts["fps"])))
            idle_dim = int(self.opts.get("idle_dim_seconds", 0))
            idle_timeout = int(self.opts.get("idle_blank_seconds", 0))
            last_reconnect_try = 0.0
            last_health_check = 0.0

            while not self.stop_event.is_set():
                now = time.monotonic()

                # Connect / reconnect USB display cleanly
                if not self.driver.connected:
                    if now - last_reconnect_try >= 2.0:
                        last_reconnect_try = now
                        if self.driver.open():
                            self.dimmed = False
                            self.driver.set_brightness(self._to_hw_brightness(self.desired_brightness))
                            self.last_activity = time.monotonic()
                            self._publish_state()
                    time.sleep(0.25)
                    continue

                idle_elapsed = now - self.last_activity

                # Idle auto-dim check (before blanking)
                if (
                    idle_dim > 0
                    and not self.driver.blanked
                    and not self.dimmed
                    and idle_elapsed >= idle_dim
                    and (idle_timeout <= 0 or idle_elapsed < idle_timeout)
                ):
                    LOG.info("Idle for %ds -> dimming brightness to %d", idle_dim, self.idle_dim_brightness)
                    self.dimmed = True
                    self.driver.set_brightness(self._to_hw_brightness(self.idle_dim_brightness))
                    self._publish_state()

                # Idle auto-blank check
                if (
                    idle_timeout > 0
                    and not self.driver.blanked
                    and idle_elapsed >= idle_timeout
                ):
                    LOG.info("Idle for %ds -> blanking display", idle_timeout)
                    self.set_blank(True)

                # Push dirty pixels
                if not self.driver.blanked:
                    if not self.driver.push_frame(curr_ptr, swap_bytes):
                        self._publish_state()
                        continue

                # Periodic Chromium watchdog & state sync
                if now - last_health_check >= 10.0:
                    last_health_check = now
                    self.chromium.ensure_alive()
                    self.chromium.check_auth_redirect()
                    self._publish_state()

                dt = time.monotonic() - now
                if dt < frame_interval:
                    time.sleep(frame_interval - dt)

        finally:
            self.stop_event.set()
            if self.http_srv:
                self.http_srv.shutdown()
            if self.mqtt:
                self.mqtt.stop()
            self.chromium.stop()
            if self.unclutter_proc:
                self.unclutter_proc.terminate()
                try:
                    self.unclutter_proc.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    self.unclutter_proc.kill()
            if self.xvfb_proc:
                self.xvfb_proc.terminate()
                try:
                    self.xvfb_proc.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    self.xvfb_proc.kill()
            if fb_mm is not None:
                fb_mm.close()
            if fb_fd >= 0:
                os.close(fb_fd)
            self.driver.close()
            LOG.info("Kiosk add-on stopped cleanly.")

        return 0


if __name__ == "__main__":
    sys.exit(KioskApp(load_options()).run())
