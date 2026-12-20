# USB Kiosk

Pure-userspace Home Assistant OS kiosk add-on for USB displays (currently supporting **DisplayLink DL-1x5** panels, tested on the MIMO VUE HD / `UM-1080CP-B`, with an extensible driver architecture).

Requires **zero kernel drivers** and survives all HAOS updates.

## Configuration

| Option | Description | Default |
|---|---|---|
| `url` | Home Assistant dashboard URL to open in Chromium kiosk mode | `http://homeassistant.local:8123` |
| `ha_token` | Optional Home Assistant Long-Lived Access Token for automatic login (no `trusted_networks` or keyboard needed) | `""` |
| `display_driver` | Display driver backend (`auto` or `dl1x5`) | `auto` |
| `usb_vid` / `usb_pid` | Hex USB Vendor/Product ID of the USB display | `17e9` / `416d` |
| `brightness` | Startup backlight brightness (`0`–`4`; on MIMO VUE HD `1` is brightest, `4` is dimmest unless `invert_brightness` is enabled) | `1` |
| `invert_brightness` | Invert brightness scale (`0` = dimmest, `4` = brightest) | `false` |
| `idle_dim_seconds` | Seconds of touch inactivity before dimming to `idle_dim_brightness` (`0` = disabled) | `60` |
| `idle_dim_brightness` | Backlight level used when idle-dimmed (`0`–`4`) | `4` |
| `idle_blank_seconds` | Seconds of touch inactivity before DPMS hardware blanking (`0` = disabled) | `300` |
| `dark_mode` | Force Chromium `prefers-color-scheme: dark` (Home Assistant dark theme) | `true` |
| `hide_cursor` | Hide the X11 mouse cursor on the touchscreen via `unclutter` | `true` |
| `fps` | Maximum frame sync rate (`1`–`30`) | `20` |
| `zoom` | Chromium UI zoom factor (`0.5`–`3.0`) | `1.0` |
| `api_port` | Local REST API port (not exposed on host LAN by default; configure in Network tab if needed) | `8765` |
| `api_token` | Optional Bearer token required on all `/api/*` requests (`Authorization: Bearer <token>`) | `""` |
| `mqtt_enabled` | Enable Home Assistant MQTT Discovery entities | `true` |
| `mqtt_host` | Leave blank to auto-discover from the HAOS Mosquitto add-on | `""` |
| `device_name` | Device name shown in Home Assistant MQTT Discovery | `USB Kiosk Display` |

## MQTT Discovery Entities

When MQTT is enabled (and Mosquitto or an external broker is reachable), the add-on automatically registers:
* **Switch (`Screen`)**: Turn display ON / OFF (hardware DPMS blanking)
* **Number (`Brightness`)**: Slider from `0` to `4` (USB HID Monitor Control)
* **Text (`Dashboard URL`)**: Dynamically switch the displayed URL (e.g. camera view)
* **Button (`Reload Dashboard`)**: Reload Chromium
* **Binary Sensor (`USB Display Connected`)**: Live USB connection state

## REST API

* `GET /api/status` — returns connection, blanking, brightness, URL, idle time
* `POST /api/brightness` — `{"level": 0..4}`
* `POST /api/blank` — `{"blank": true|false}`
* `POST /api/url` — `{"url": "http://..."}`
* `POST /api/reload` — reloads the active page
