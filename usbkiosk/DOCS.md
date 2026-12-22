# USB Kiosk

Pure-userspace Home Assistant OS **App (Add-on)** for USB displays — currently supporting **DisplayLink DL-1x5** panels (`17e9:*`), tested on the **MIMO VUE HD (`UM-1080CP-B`)** with a Raspberry Pi 5.

* **Zero kernel drivers** — survives every HAOS update.
* **Protection Mode stays ON** — both video and USB HID touch run in userspace via `libusb-1.0`.

> **Compatibility note:** Newer DisplayLink DL-3xxx / DL-5xxx / DL-6xxx panels (such as MIMO Myst `MY-1090CP` or Logitech Tap) use DisplayLink's closed compression protocol and are **not** supported.

## Quick Start

1. *(Recommended)* Create a dedicated non-admin, **Local access only** Home Assistant user named `kiosk`.
2. Open an incognito browser tab, log in as `kiosk`, go to **Profile → Security → Long-Lived Access Tokens**, and create a token.
3. Paste that token into **Home Assistant Token (`ha_token`)** in the **Configuration** tab.
4. Set **Dashboard URL (`url`)** to your dashboard (e.g. `http://homeassistant.local:8123` or `http://homeassistant.local:8123/dashboard-kiosk/0?kiosk` if using HACS `kiosk-mode`).
5. Click **Start**.

## Configuration

| Option | Description | Default |
|---|---|---|
| `url` | Home Assistant dashboard URL to open in Chromium kiosk mode (`http://` or `https://`) | `http://homeassistant.local:8123` |
| `ha_token` | Optional Long-Lived Access Token for automatic login (no `trusted_networks` or keyboard needed) | `""` |
| `display_driver` | Display driver backend (`auto` or `dl1x5`) | `auto` |
| `usb_vid` | Hex USB Vendor ID of the display | `17e9` |
| `usb_pid` | Optional hex USB Product ID (leave empty to auto-detect any matching DL-1x5 display) | `""` |
| `brightness` | Startup backlight brightness (`0`–`4`; on MIMO VUE HD `1` is brightest and `4` is dimmest unless `invert_brightness` is enabled) | `1` |
| `invert_brightness` | Invert brightness scale so `0` is dimmest and `4` is brightest | `false` |
| `idle_dim_seconds` | Seconds of touch inactivity before dimming to `idle_dim_brightness` (`0` = disabled) | `60` |
| `idle_dim_brightness` | Backlight level used while idle-dimmed (`0`–`4`) | `4` |
| `idle_dim_opacity` | Software black overlay opacity applied on top of hardware dimming (`0.0` = off, `0.7` = 70% darker, `1.0` = black) | `0.7` |
| `idle_blank_seconds` | Seconds of touch inactivity before blanking (sends a solid black frame + DPMS) (`0` = disabled) | `300` |
| `dark_mode` | Force Chromium `prefers-color-scheme: dark` (Home Assistant dark theme) | `true` |
| `hide_cursor` | Hide the X11 mouse cursor on the touchscreen via `unclutter` | `true` |
| `fps` | Maximum frame sync rate (`1`–`30`) | `20` |
| `zoom` | Chromium UI zoom factor (`0.5`–`3.0`) | `1.0` |
| `api_token` | Optional Bearer token required on all `/api/*` requests (`Authorization: Bearer <token>`) | `""` |
| `mqtt_enabled` | Enable Home Assistant MQTT Discovery entities | `true` |
| `mqtt_host` | Leave blank to auto-discover the HAOS Mosquitto app (external broker only) | `""` |
| `mqtt_port` | External MQTT broker port | `1883` |
| `mqtt_username` | External MQTT broker username | `""` |
| `mqtt_password` | External MQTT broker password | `""` |
| `mqtt_prefix` | Home Assistant MQTT discovery topic prefix | `homeassistant` |
| `device_name` | Friendly device name shown in Home Assistant (entity IDs derive from this name) | `USB Kiosk Display` |

## MQTT Discovery Entities

When MQTT is enabled (and Mosquitto or an external broker is reachable), the app registers:

* **Switch (`Screen`)**: Turn display ON / OFF (hardware DPMS blanking)
* **Number (`Brightness`)**: Slider from `0` to `4` (USB HID Monitor Control)
* **Text (`Dashboard URL`)** *(config)*: Dynamically switch the displayed URL (e.g. camera view)
* **Button (`Reload Dashboard`)** *(config)*: Reload Chromium
* **Binary Sensor (`USB Display Connected`)** *(diagnostic)*: Live USB connection state

### Example Automations

With the default `device_name` (`USB Kiosk Display`):

* **Night dimming:** At 22:00 set `number.usb_kiosk_display_brightness` to `4` (dimmest on MIMO); at 07:00 set to `1` (brightest).
* **Motion wake:** When a motion sensor triggers, turn on `switch.usb_kiosk_display_screen`.
* **Doorbell camera popup:** Set `text.usb_kiosk_display_dashboard_url` to your camera dashboard for 30s, then switch back.

## REST API

The REST API binds to port `8765` inside the container and is **disabled on the LAN by default**. To expose it:

1. Assign a host port for `8765/tcp` in the **Network** tab.
2. Set a strong **REST API Token (`api_token`)** in **Configuration**.

Endpoints:

* `GET /api/status` — connection, blanking, brightness, URL, idle time
* `POST /api/brightness` — `{"level": 0..4}`
* `POST /api/blank` — `{"blank": true|false}`
* `POST /api/url` — `{"url": "http://..."}`
* `POST /api/reload` — reloads the active page

```bash
curl -H "Authorization: Bearer <api_token>" http://homeassistant.local:8765/api/status
curl -X POST -H "Authorization: Bearer <api_token>" \
  -H "Content-Type: application/json" \
  -d '{"blank": true}' \
  http://homeassistant.local:8765/api/blank
```

## Troubleshooting

* **Screen stays black / "No display found":**
  * Check **Settings → System → Hardware → All Hardware** (or run `ha hardware info`) to confirm a `17e9:*` USB device is detected.
  * On a Raspberry Pi, a large Zigbee dongle can physically block adjacent USB ports — use a short USB extension cable if needed.
  * Leave `usb_pid` empty unless you have multiple DisplayLink displays attached.
* **Touch is not working:**
  * Check the app logs for `Opened USB HID touch` or `evdev`. The app automatically reads the HID report descriptor over sysfs/libusb even with Protection Mode ON.
  * If a previous crashed session left the kernel driver detached, unplug and replug the USB cable once.
* **Dashboard asks to log in or shows "Error while loading the page home":**
  * Verify `ha_token` belongs to a valid HA user (created while logged in as that user in an incognito tab).
  * If using HACS `kiosk-mode`, append `?kiosk` to your `url`.
* **Healthy startup logs look like:**
  * `Xvfb ready (1280x800x16, swap_bytes=true)`
  * `started Chromium (/usr/bin/chromium) -> http://...`
  * `published MQTT Discovery configs under homeassistant/*/usb_kiosk_display/*`
  * `ha_token already present in localStorage; skipping reload` (on subsequent restarts)
