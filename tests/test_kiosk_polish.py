"""Unit tests for dark mode, brightness inversion, and idle dim / wake restoration."""
import sys
import unittest
from pathlib import Path
from unittest.mock import MagicMock, patch

APP_DIR = Path(__file__).resolve().parents[1] / "usbkiosk" / "rootfs" / "opt" / "usbkiosk"
sys.path.insert(0, str(APP_DIR))

import usbkiosk  # noqa: E402


class FakeDriver:
    name = "Fake Display"
    width = 1280
    height = 800
    max_brightness = 4

    def __init__(self):
        self.connected = True
        self.blanked = False
        self.brightness = 1
        self.brightness_history = []
        self.blank_history = []

    def set_brightness(self, level: int) -> bool:
        self.brightness = level
        self.brightness_history.append(level)
        return True

    def set_blank(self, blank: bool) -> bool:
        self.blanked = blank
        self.blank_history.append(blank)
        return True


class TestKioskPolish(unittest.TestCase):
    def _make_app(self, **overrides):
        opts = usbkiosk.load_options()
        opts.update(overrides)
        fake = FakeDriver()
        with patch.object(usbkiosk, "create_display_driver", return_value=fake):
            app = usbkiosk.KioskApp(opts)
        return app, fake

    def test_apply_color_scheme_dark_and_light(self) -> None:
        for dark, expected in ((True, "dark"), (False, "light")):
            ctrl = usbkiosk.ChromiumController(1280, 800, 1.0, "http://ha:8123", dark_mode=dark)
            ctrl._get_active_page = MagicMock(return_value={"url": "http://ha:8123/home"})
            ctrl._cdp_send = MagicMock(return_value={"result": {}})
            self.assertTrue(ctrl.apply_color_scheme(wait_seconds=1.0))
            ctrl._cdp_send.assert_called_once_with(
                "Emulation.setEmulatedMedia",
                {"features": [{"name": "prefers-color-scheme", "value": expected}]},
            )

    def test_brightness_inversion_mapping(self) -> None:
        app, fake = self._make_app(brightness=4, invert_brightness=True)
        # Logical 4 (brightest) -> HW 0; Logical 0 (dimmest) -> HW 4
        app.set_brightness(4)
        self.assertEqual(fake.brightness, 0)
        self.assertEqual(app._from_hw_brightness(fake.brightness), 4)

        app.set_brightness(0)
        self.assertEqual(fake.brightness, 4)
        self.assertEqual(app._from_hw_brightness(fake.brightness), 0)

    def test_idle_dim_restores_active_brightness_on_activity(self) -> None:
        # MIMO VUE HD style: 1 = brightest, 4 = dimmest (invert_brightness=False)
        app, fake = self._make_app(brightness=1, idle_dim_brightness=4, invert_brightness=False)
        app.dimmed = True
        fake.brightness = 4

        app.record_activity()
        self.assertFalse(app.dimmed)
        self.assertEqual(fake.brightness, 1)

    def test_unblank_restores_desired_brightness(self) -> None:
        app, fake = self._make_app(brightness=1, idle_dim_brightness=4, invert_brightness=False)
        app.dimmed = True
        fake.brightness = 4
        app.set_blank(True)
        self.assertTrue(fake.blanked)

        app.set_blank(False)
        self.assertFalse(fake.blanked)
        self.assertFalse(app.dimmed)
        self.assertEqual(fake.brightness, 1)


if __name__ == "__main__":
    unittest.main()
