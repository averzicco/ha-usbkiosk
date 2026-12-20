"""End-to-end test using real Xvfb + Chromium against a mock Home Assistant server.

Simulates:
  1. Fresh boot: / redirects to /auth/authorize -> ha_token injected -> /home loads async JS chunk.
  2. Restart with persisted profile: / redirects to /home -> inject_ha_token() must NOT abort the
     in-flight /home-chunk.js ES module import.
"""
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

APP_DIR = Path(__file__).resolve().parents[1] / "usbkiosk" / "rootfs" / "opt" / "usbkiosk"
sys.path.insert(0, str(APP_DIR))

import usbkiosk  # noqa: E402

HAS_XVFB = shutil.which("Xvfb") is not None
HAS_CHROME = any(shutil.which(n) for n in ("chromium", "chromium-browser", "google-chrome"))
try:
    import websocket  # noqa: F401
    HAS_WS = True
except ImportError:
    HAS_WS = False


def _start_mock_ha_server() -> tuple[ThreadingHTTPServer, int]:
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            pass

        def do_GET(self):
            if self.path == "/":
                html = b"""<!doctype html><html><body><script>
                const t = localStorage.getItem('hassTokens');
                if (t && t.includes('test-llat-token')) {
                    location.replace('/home');
                } else {
                    location.replace('/auth/authorize?client_id=test');
                }
                </script></body></html>"""
                self.send_response(200)
                self.send_header("Content-Type", "text/html")
                self.end_headers()
                self.wfile.write(html)
            elif self.path.startswith("/auth/authorize"):
                html = b"<!doctype html><html><body><h1>Login Required</h1></body></html>"
                self.send_response(200)
                self.send_header("Content-Type", "text/html")
                self.end_headers()
                self.wfile.write(html)
            elif self.path == "/home":
                html = b"""<!doctype html><html><body>
                <div id="state">loading</div>
                <script type="module">
                  try {
                    const mod = await import('/home-chunk.js');
                    document.getElementById('state').textContent = mod.status;
                  } catch (e) {
                    document.getElementById('state').textContent = 'Error while loading the page home';
                  }
                </script></body></html>"""
                self.send_response(200)
                self.send_header("Content-Type", "text/html")
                self.end_headers()
                self.wfile.write(html)
            elif self.path == "/home-chunk.js":
                time.sleep(0.35)
                js = b"export const status = 'HOME_OK';\n"
                self.send_response(200)
                self.send_header("Content-Type", "application/javascript")
                self.end_headers()
                self.wfile.write(js)
            else:
                self.send_error(404)

    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    port = srv.server_address[1]
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv, port


@unittest.skipUnless(HAS_XVFB and HAS_CHROME and HAS_WS, "Requires Xvfb, Chromium, and websocket-client")
class TestE2EChromiumAuth(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self._orig_data_dir = usbkiosk.DATA_DIR
        self._orig_display = usbkiosk.DISPLAY_NUM
        self._orig_find_chrome = usbkiosk.find_chromium_binary
        usbkiosk.DATA_DIR = Path(self._tmp.name)
        usbkiosk.DISPLAY_NUM = ":97"
        # Prefer google-chrome on Ubuntu CI runners (avoid snap chromium wrapper)
        if shutil.which("google-chrome"):
            usbkiosk.find_chromium_binary = lambda: shutil.which("google-chrome")
        self.xvfb = subprocess.Popen(
            ["Xvfb", ":97", "-screen", "0", "1280x800x16", "-ac", "-nolisten", "tcp"],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        time.sleep(0.6)
        self.srv, self.port = _start_mock_ha_server()

    def tearDown(self) -> None:
        self.srv.shutdown()
        self.xvfb.terminate()
        try:
            self.xvfb.wait(timeout=3)
        except subprocess.TimeoutExpired:
            self.xvfb.kill()
        usbkiosk.DATA_DIR = self._orig_data_dir
        usbkiosk.DISPLAY_NUM = self._orig_display
        usbkiosk.find_chromium_binary = self._orig_find_chrome
        self._tmp.cleanup()

    def _wait_state(self, ctrl: usbkiosk.ChromiumController, expected: str, timeout: float = 10.0) -> str:
        deadline = time.monotonic() + timeout
        last = ""
        while time.monotonic() < deadline:
            res = ctrl._cdp_send(
                "Runtime.evaluate",
                {"expression": "document.getElementById('state')?.textContent || ''", "returnByValue": True},
            )
            if isinstance(res, dict):
                last = str(res.get("result", {}).get("result", {}).get("value", "") or "")
                if last == expected:
                    return last
            time.sleep(0.2)
        return last

    def test_fresh_boot_and_restart_load_home_cleanly(self) -> None:
        url = f"http://127.0.0.1:{self.port}/"

        # 1. Fresh boot: redirects to /auth/authorize, then ha_token injects and loads /home
        ctrl1 = usbkiosk.ChromiumController(1280, 800, 1.0, url, ha_token="test-llat-token")
        ctrl1.start()
        try:
            self.assertTrue(ctrl1.inject_ha_token(wait_seconds=15.0))
            self.assertEqual(self._wait_state(ctrl1, "HOME_OK"), "HOME_OK")
        finally:
            ctrl1.stop()

        # 2. Restart with persisted profile: / -> /home; inject_ha_token must NOT abort /home-chunk.js
        ctrl2 = usbkiosk.ChromiumController(1280, 800, 1.0, url, ha_token="test-llat-token")
        ctrl2.start()
        try:
            self.assertTrue(ctrl2.inject_ha_token(wait_seconds=15.0))
            self.assertEqual(self._wait_state(ctrl2, "HOME_OK"), "HOME_OK")
        finally:
            ctrl2.stop()


if __name__ == "__main__":
    unittest.main()
