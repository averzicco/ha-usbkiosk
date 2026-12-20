"""Home Assistant MQTT Discovery bridge for USB Display Kiosk."""
from __future__ import annotations

import json
import logging
import os
import re
import urllib.request
from typing import Any, Callable

LOG = logging.getLogger("usbkiosk.mqtt")


def fetch_supervisor_mqtt() -> dict[str, Any] | None:
    """Fetch MQTT broker credentials from Home Assistant Supervisor if available."""
    token = os.environ.get("SUPERVISOR_TOKEN") or os.environ.get("HASSIO_TOKEN")
    if not token:
        for p in (
            "/run/s6/container_environment/SUPERVISOR_TOKEN",
            "/run/s6/container_environment/HASSIO_TOKEN",
        ):
            try:
                val = open(p, "r", encoding="utf-8").read().strip()
                if val:
                    token = val
                    break
            except OSError:
                pass
    if not token:
        LOG.info("SUPERVISOR_TOKEN not found; skipping Supervisor MQTT auto-discovery")
        return None
    req = urllib.request.Request(
        "http://supervisor/services/mqtt",
        headers={"Authorization": f"Bearer {token}"},
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            payload = json.loads(resp.read().decode())
            if payload.get("result") == "ok" and isinstance(payload.get("data"), dict):
                return payload["data"]
            LOG.warning("Unexpected Supervisor MQTT response: %s", payload)
    except Exception as e:
        LOG.warning("Could not query Supervisor MQTT service: %s", e)
    return None


class MqttBridge:
    def __init__(
        self,
        *,
        host: str,
        port: int,
        username: str,
        password: str,
        discovery_prefix: str,
        device_name: str,
        model_name: str,
        max_brightness: int,
        on_set_screen: Callable[[bool], None],
        on_set_brightness: Callable[[int], None],
        on_set_url: Callable[[str], None],
        on_reload: Callable[[], None],
    ):
        self._host = host
        self._port = port
        self._username = username
        self._password = password
        self._prefix = discovery_prefix.strip("/") or "homeassistant"
        self._device_name = device_name
        self._model_name = model_name
        self._max_brightness = max_brightness
        self._on_set_screen = on_set_screen
        self._on_set_brightness = on_set_brightness
        self._on_set_url = on_set_url
        self._on_reload = on_reload

        slug = re.sub(r"[^a-z0-9]+", "_", device_name.lower()).strip("_") or "usbkiosk"
        self._node_id = slug
        self._base = f"usbkiosk/{slug}"
        self._avail_topic = f"{self._base}/availability"
        self._client = None
        self._connected = False

    def start(self) -> bool:
        try:
            import paho.mqtt.client as mqtt
        except ImportError:
            LOG.warning("paho-mqtt not installed; MQTT Discovery disabled")
            return False

        if not self._host:
            sup = fetch_supervisor_mqtt()
            if sup:
                self._host = sup.get("host", "")
                self._port = int(sup.get("port", 1883))
                self._username = sup.get("username", "") or ""
                self._password = sup.get("password", "") or ""
                LOG.info("Auto-discovered MQTT broker from Supervisor: %s:%d", self._host, self._port)

        if not self._host:
            LOG.info("No MQTT host configured or discovered; MQTT disabled")
            return False

        if hasattr(mqtt, "CallbackAPIVersion"):
            client = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id=f"ha_{self._node_id}")
        else:
            client = mqtt.Client(client_id=f"ha_{self._node_id}")

        if self._username:
            client.username_pw_set(self._username, self._password)

        client.will_set(self._avail_topic, payload="offline", retain=True)
        client.on_connect = self._on_connect
        client.on_disconnect = self._on_disconnect
        client.on_message = self._on_message
        client.reconnect_delay_set(min_delay=2, max_delay=30)

        try:
            client.connect_async(self._host, self._port, keepalive=60)
            client.loop_start()
            self._client = client
            return True
        except Exception as e:
            LOG.error("MQTT start failed: %s", e)
            return False

    def stop(self) -> None:
        if self._client:
            try:
                self._client.publish(self._avail_topic, "offline", retain=True)
                self._client.loop_stop()
                self._client.disconnect()
            except Exception:
                pass
            self._client = None
            self._connected = False

    def _device_info(self) -> dict[str, Any]:
        return {
            "identifiers": [f"ha_usbkiosk_{self._node_id}"],
            "name": self._device_name,
            "manufacturer": "USB Kiosk",
            "model": self._model_name,
            "sw_version": "0.1.0",
        }

    def _publish_discovery(self) -> None:
        if not self._client:
            return
        dev = self._device_info()
        entities = [
            (
                "switch",
                "screen",
                {
                    "name": "Screen",
                    "unique_id": f"{self._node_id}_screen",
                    "state_topic": f"{self._base}/screen/state",
                    "command_topic": f"{self._base}/screen/set",
                    "payload_on": "ON",
                    "payload_off": "OFF",
                    "icon": "mdi:monitor",
                    "availability_topic": self._avail_topic,
                    "device": dev,
                },
            ),
            (
                "number",
                "brightness",
                {
                    "name": "Brightness",
                    "unique_id": f"{self._node_id}_brightness",
                    "state_topic": f"{self._base}/brightness/state",
                    "command_topic": f"{self._base}/brightness/set",
                    "min": 0,
                    "max": self._max_brightness,
                    "step": 1,
                    "mode": "slider",
                    "icon": "mdi:brightness-6",
                    "availability_topic": self._avail_topic,
                    "device": dev,
                },
            ),
            (
                "button",
                "reload",
                {
                    "name": "Reload Dashboard",
                    "unique_id": f"{self._node_id}_reload",
                    "command_topic": f"{self._base}/reload/set",
                    "icon": "mdi:refresh",
                    "availability_topic": self._avail_topic,
                    "device": dev,
                },
            ),
            (
                "text",
                "url",
                {
                    "name": "Dashboard URL",
                    "unique_id": f"{self._node_id}_url",
                    "state_topic": f"{self._base}/url/state",
                    "command_topic": f"{self._base}/url/set",
                    "icon": "mdi:web",
                    "availability_topic": self._avail_topic,
                    "device": dev,
                },
            ),
            (
                "binary_sensor",
                "usb_connected",
                {
                    "name": "USB Display Connected",
                    "unique_id": f"{self._node_id}_usb_connected",
                    "state_topic": f"{self._base}/usb_connected/state",
                    "payload_on": "ON",
                    "payload_off": "OFF",
                    "device_class": "connectivity",
                    "availability_topic": self._avail_topic,
                    "device": dev,
                },
            ),
        ]

        for component, obj_id, cfg in entities:
            topic = f"{self._prefix}/{component}/{self._node_id}/{obj_id}/config"
            self._client.publish(topic, json.dumps(cfg), retain=True)

        self._client.publish(self._avail_topic, "online", retain=True)
        LOG.info("Published MQTT Discovery configs under %s/*/%s/*", self._prefix, self._node_id)

    def _on_connect(self, client, userdata, flags, reason_code, properties=None):
        self._connected = True
        LOG.info("Connected to MQTT broker %s:%d", self._host, self._port)
        client.subscribe(f"{self._base}/screen/set")
        client.subscribe(f"{self._base}/brightness/set")
        client.subscribe(f"{self._base}/url/set")
        client.subscribe(f"{self._base}/reload/set")
        self._publish_discovery()

    def _on_disconnect(self, client, userdata, *args):
        self._connected = False
        LOG.warning("Disconnected from MQTT broker")

    def _on_message(self, client, userdata, msg):
        topic = msg.topic
        payload = msg.payload.decode("utf-8", errors="ignore").strip()
        LOG.debug("MQTT rx %s -> %s", topic, payload)
        try:
            if topic == f"{self._base}/screen/set":
                self._on_set_screen(payload.upper() in ("ON", "1", "TRUE"))
            elif topic == f"{self._base}/brightness/set":
                self._on_set_brightness(int(float(payload)))
            elif topic == f"{self._base}/url/set" and payload:
                self._on_set_url(payload)
            elif topic == f"{self._base}/reload/set":
                self._on_reload()
        except Exception as e:
            LOG.error("Error handling MQTT message on %s: %s", topic, e)

    def publish_state(
        self, *, connected: bool, blanked: bool, brightness: int, url: str
    ) -> None:
        if not self._client or not self._connected:
            return
        self._client.publish(
            f"{self._base}/usb_connected/state", "ON" if connected else "OFF", retain=True
        )
        self._client.publish(
            f"{self._base}/screen/state", "OFF" if blanked else "ON", retain=True
        )
        self._client.publish(f"{self._base}/brightness/state", str(brightness), retain=True)
        self._client.publish(f"{self._base}/url/state", url, retain=True)
