# Home Assistant USB Kiosk (`ha-usbkiosk`)

A **Home Assistant OS (HAOS) Add-on** that drives USB touchscreens — starting with **DisplayLink DL-1x5** panels (tested on the MIMO VUE HD / `UM-1080CP-B`, USB `17e9:416d`, with live EDID detection for other DL-1x5 displays) — **100% in userspace** via `libusb-1.0` + `Xvfb` + Chromium, with **no kernel drivers required**.

Built for both **ARM64 (`aarch64`, Raspberry Pi 5)** and **x86_64 (`amd64`)**.

## Features
* **Single compiled Go binary** — no Python runtime in the container; pure-Go dirty-span + RLE DisplayLink encoder (`internal/driver/dl1x5_enc.go`).
* **Zero kernel modifications** — works on stock Home Assistant OS with Protection Mode ON and survives every OS update.
* **Hardware DPMS blanking + idle auto-dim + tap-to-wake** — dims and sleeps the LCD on inactivity and wakes on first tap without accidentally clicking buttons.
* **USB HID backlight brightness (`0`–`4`)** — controls VESA Monitor Control over USB HID where supported (with optional `invert_brightness`).
* **Pure-userspace `libusb` HID touch fallback** — reads touch coordinates directly over USB when HAOS Protection Mode blocks `/dev/input/event*`.
* **REST API + MQTT Discovery** — control screen power, brightness, reload, and live dashboard URL directly from Home Assistant automations.
* **Pluggable display driver architecture** (`internal/driver/`) — ready for additional USB/userspace display backends.

## Local Container Test (on Linux `amd64` or `aarch64`)

```bash
cd ha-usbkiosk/usbkiosk
sudo podman build -t ha-usbkiosk .

mkdir -p /tmp/usbkiosk_test_data
cat << 'EOF' > /tmp/usbkiosk_test_data/options.json
{
  "url": "http://homeassistant.local:8123",
  "brightness": 4,
  "idle_blank_seconds": 300,
  "fps": 20,
  "mqtt_enabled": false
}
EOF

sudo podman run --rm -it \
  --privileged \
  -v /dev/bus/usb:/dev/bus/usb \
  -v /dev/input:/dev/input \
  -v /tmp/usbkiosk_test_data:/data \
  -p 8765:8765 \
  ha-usbkiosk
```

## Installing on Raspberry Pi 5 (HAOS)

### Option A: Local Add-on
1. Copy the `usbkiosk/` folder to `/addons/usbkiosk` on your Home Assistant OS host (via Samba or SSH).
2. In Home Assistant, go to **Settings → Add-ons → Add-on Store**, click **⋮ → Check for updates**, and install **USB Kiosk** under *Local add-ons*.

### Option B: GitHub Custom Repository (with Prebuilt Multi-Arch Images)
1. Push this repo to GitHub and update the `url:` field in `repository.yaml` and `usbkiosk/config.yaml`.
2. To distribute prebuilt `aarch64` + `amd64` images from GHCR, add `image: ghcr.io/<your-user>/ha-usbkiosk-{arch}` to `usbkiosk/config.yaml` and remove `--test` from `.github/workflows/build.yaml`.
3. Add your GitHub repo URL in **Settings → Add-ons → Add-on Store → ⋮ → Repositories**.
