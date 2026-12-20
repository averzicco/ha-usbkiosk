"""Unit tests for ChromiumController ha_token injection and auth redirect handling."""
import json
import sys
import unittest
from pathlib import Path
from unittest.mock import MagicMock

APP_DIR = Path(__file__).resolve().parents[1] / "usbkiosk" / "rootfs" / "opt" / "usbkiosk"
sys.path.insert(0, str(APP_DIR))

import usbkiosk  # noqa: E402


class TestHaTokenInjection(unittest.TestCase):
    def _make_controller(self, url="http://homeassistant.local:8123", token="secret-jwt-123"):
        return usbkiosk.ChromiumController(1280, 800, 1.0, url, ha_token=token)

    def test_fresh_boot_on_auth_page_injects_and_navigates(self) -> None:
        ctrl = self._make_controller()
        ctrl._get_active_page = MagicMock(return_value={
            "type": "page",
            "url": "http://homeassistant.local:8123/auth/authorize?client_id=...",
            "webSocketDebuggerUrl": "ws://127.0.0.1:9222/devtools/page/1",
        })
        calls = []

        def fake_cdp(method, params=None):
            calls.append((method, params))
            if method == "Runtime.evaluate" and "getItem" in params["expression"]:
                return {"result": {"result": {"value": ""}}}
            return {"result": {}}

        ctrl._cdp_send = fake_cdp
        self.assertTrue(ctrl.inject_ha_token(wait_seconds=1.0))

        methods = [m for m, _ in calls]
        self.assertEqual(methods, ["Runtime.evaluate", "Runtime.evaluate", "Page.navigate"])
        self.assertIn("secret-jwt-123", calls[1][1]["expression"])
        self.assertEqual(calls[2][1]["url"], "http://homeassistant.local:8123")

    def test_restart_already_authenticated_does_not_interrupt_home_load(self) -> None:
        """Regression test for v0.1.6: HA redirects / -> /home; must NOT reload mid-load."""
        ctrl = self._make_controller()
        ctrl._get_active_page = MagicMock(return_value={
            "type": "page",
            "url": "http://homeassistant.local:8123/home",
            "webSocketDebuggerUrl": "ws://127.0.0.1:9222/devtools/page/1",
        })
        existing_tokens = json.dumps({"access_token": "secret-jwt-123"})
        calls = []

        def fake_cdp(method, params=None):
            calls.append((method, params))
            if method == "Runtime.evaluate" and "getItem" in params["expression"]:
                return {"result": {"result": {"value": existing_tokens}}}
            return {"result": {}}

        ctrl._cdp_send = fake_cdp
        self.assertTrue(ctrl.inject_ha_token(wait_seconds=1.0))

        # Only the localStorage check should run — NO setItem, NO navigate, NO reload!
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][0], "Runtime.evaluate")

    def test_rotated_token_updates_storage_and_reloads_once(self) -> None:
        ctrl = self._make_controller(token="new-token-456")
        ctrl._get_active_page = MagicMock(return_value={
            "type": "page",
            "url": "http://homeassistant.local:8123/home",
            "webSocketDebuggerUrl": "ws://127.0.0.1:9222/devtools/page/1",
        })
        old_tokens = json.dumps({"access_token": "old-token-123"})
        calls = []

        def fake_cdp(method, params=None):
            calls.append((method, params))
            if method == "Runtime.evaluate" and "getItem" in params["expression"]:
                return {"result": {"result": {"value": old_tokens}}}
            return {"result": {}}

        ctrl._cdp_send = fake_cdp
        self.assertTrue(ctrl.inject_ha_token(wait_seconds=1.0))

        methods = [m for m, _ in calls]
        self.assertEqual(methods, ["Runtime.evaluate", "Runtime.evaluate", "Page.navigate"])
        self.assertIn("new-token-456", calls[1][1]["expression"])

    def test_check_auth_redirect_reinjects_only_on_auth_authorize(self) -> None:
        ctrl = self._make_controller()
        ctrl.inject_ha_token = MagicMock(return_value=True)

        # Normal dashboard page -> do nothing
        ctrl._get_active_page = MagicMock(return_value={"url": "http://homeassistant.local:8123/lovelace/0"})
        ctrl.check_auth_redirect()
        ctrl.inject_ha_token.assert_not_called()

        # Auth redirect -> re-inject
        ctrl._get_active_page = MagicMock(return_value={"url": "http://homeassistant.local:8123/auth/authorize"})
        ctrl.check_auth_redirect()
        ctrl.inject_ha_token.assert_called_once()


if __name__ == "__main__":
    unittest.main()
