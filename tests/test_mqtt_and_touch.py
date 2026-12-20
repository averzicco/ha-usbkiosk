"""Unit tests for MQTT Discovery bridge and touch device matching."""
import json
import sys
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

APP_DIR = Path(__file__).resolve().parents[1] / "usbkiosk" / "rootfs" / "opt" / "usbkiosk"
sys.path.insert(0, str(APP_DIR))

import mqtt_bridge  # noqa: E402
import touch  # noqa: E402


SAMPLE_INPUT_DEVICES = """\
I: Bus=0019 Vendor=0001 Product=0001 Version=0100
N: Name="pwr_button"
H: Handlers=kbd event0

I: Bus=0003 Vendor=266e Product=0110 Version=0111
N: Name="MultimediaLink Inc. SiS HID Touch Controller"
H: Handlers=mouse0 event1
B: PROP=2
"""


class TestMqttAndTouch(unittest.TestCase):
    def test_find_touch_prefers_sis_hid(self) -> None:
        with patch.object(Path, "read_text", return_value=SAMPLE_INPUT_DEVICES):
            found = touch.find_touch_event_device()
        self.assertEqual(
            found,
            ("/dev/input/event1", "MultimediaLink Inc. SiS HID Touch Controller", 0x266E, 0x0110),
        )

    def test_mqtt_discovery_and_commands(self) -> None:
        screen_cb = MagicMock()
        bright_cb = MagicMock()
        url_cb = MagicMock()
        reload_cb = MagicMock()

        bridge = mqtt_bridge.MqttBridge(
            host="core-mosquitto",
            port=1883,
            username="addons",
            password="pw",
            discovery_prefix="homeassistant",
            device_name="Hallway Kiosk",
            model_name="MIMO VUE HD",
            max_brightness=4,
            on_set_screen=screen_cb,
            on_set_brightness=bright_cb,
            on_set_url=url_cb,
            on_reload=reload_cb,
        )
        fake_client = MagicMock()
        bridge._client = fake_client
        bridge._on_connect(fake_client, None, None, 0)

        topics = [call.args[0] for call in fake_client.publish.call_args_list]
        self.assertIn("homeassistant/switch/hallway_kiosk/screen/config", topics)
        self.assertIn("homeassistant/number/hallway_kiosk/brightness/config", topics)
        self.assertIn("homeassistant/button/hallway_kiosk/reload/config", topics)
        self.assertIn("homeassistant/text/hallway_kiosk/url/config", topics)
        self.assertIn("homeassistant/binary_sensor/hallway_kiosk/usb_connected/config", topics)
        self.assertIn("usbkiosk/hallway_kiosk/availability", topics)

        # Verify command handling
        bridge._on_message(fake_client, None, SimpleNamespace(topic="usbkiosk/hallway_kiosk/screen/set", payload=b"OFF"))
        screen_cb.assert_called_once_with(False)

        bridge._on_message(fake_client, None, SimpleNamespace(topic="usbkiosk/hallway_kiosk/brightness/set", payload=b"3"))
        bright_cb.assert_called_once_with(3)

        bridge._on_message(fake_client, None, SimpleNamespace(topic="usbkiosk/hallway_kiosk/url/set", payload=b"http://ha:8123/cam"))
        url_cb.assert_called_once_with("http://ha:8123/cam")

        bridge._on_message(fake_client, None, SimpleNamespace(topic="usbkiosk/hallway_kiosk/reload/set", payload=b"PRESS"))
        reload_cb.assert_called_once()


if __name__ == "__main__":
    unittest.main()
