# Home Assistant USB Kiosk (`ha-usbkiosk`)

[![Test & Build](https://github.com/averzicco/ha-usbkiosk/actions/workflows/build.yaml/badge.svg)](https://github.com/averzicco/ha-usbkiosk/actions/workflows/build.yaml)
[![CodeQL](https://github.com/averzicco/ha-usbkiosk/actions/workflows/codeql.yaml/badge.svg)](https://github.com/averzicco/ha-usbkiosk/actions/workflows/codeql.yaml)
[![Latest Release](https://img.shields.io/github/v/release/averzicco/ha-usbkiosk)](https://github.com/averzicco/ha-usbkiosk/releases)
[![License: MIT](https://img.shields.io/github/license/averzicco/ha-usbkiosk)](LICENSE)

[![Open your Home Assistant instance and show the add add-on repository dialog with a specific repository URL pre-filled.](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Faverzicco%2Fha-usbkiosk)

A **Home Assistant OS (HAOS) App / Add-on** that drives **USB touchscreens** (starting with **DisplayLink DL-1x5** panels) **100% in userspace** — a single compiled Go binary + Chromium/Xvfb with **zero kernel drivers**, **Protection Mode ON**, and **prebuilt, Cosign-signed multi-arch images** (`aarch64` + `amd64`).

## Features
* **Single compiled Go binary** — pure-Go dirty-span + RLE DisplayLink encoder, zero Python runtime in the container.
* **Zero kernel modifications & Protection Mode ON** — survives every HAOS update; reads both DisplayLink video and USB HID touch directly over `libusb-1.0`.
* **Auto-detection** — automatically detects any DisplayLink DL-1x5 display (`17e9:*`, reading EDID over USB) and any standard USB HID Digitizer touchscreen.
* **Hardware DPMS blanking, idle auto-dim & tap-to-wake** — dims on idle, sleeps the LCD panel, and wakes on first tap without clicking underlying dashboard cards.
* **USB HID backlight brightness (`0`–`4`)** — controls VESA Monitor Control over USB HID (with optional `invert_brightness`).
* **Dark mode & hidden cursor** — forces `prefers-color-scheme: dark` and hides the mouse pointer via `unclutter`.
* **Automatic MQTT Discovery + optional REST API** — auto-discovers Mosquitto credentials via HAOS Supervisor (`Screen` switch, `Brightness` slider, `Dashboard URL` text, `Reload` button, `USB Display Connected` sensor).
* **Safe authentication** — supports a Home Assistant Long-Lived Access Token (`ha_token`) scoped to a non-admin, local-only `kiosk` user (no `trusted_networks` needed).
* **Supply-chain security** — keyless Sigstore Cosign signatures, GitHub SLSA Build Provenance attestations, and SPDX SBOMs on every published GHCR image.

## Tested Hardware

| Display | USB Display ID | USB Touch ID | Status |
|---|---|---|---|
| MIMO VUE HD (`UM-1080CP-B` / ASUS Google Meet Touch Panel) | `17e9:416d` | `266e:0110` (SiS HID) | Tested on Raspberry Pi 5 (HAOS) |
| Other DisplayLink DL-1x5 (`17e9:*`) + USB HID touchscreens | `17e9:*` (auto) | Auto-detected via HID descriptor | Supported (please open a Hardware Report issue!) |

> **Note:** Newer DisplayLink DL-3xxx / DL-5xxx / DL-6xxx panels (such as MIMO Myst `MY-1090CP` or Logitech Tap) use DisplayLink's closed compression protocol (`evdi` + `DisplayLinkManager`) and are **not** supported by the open DL-1x5 driver.

## Quick Start (Home Assistant OS)

1. Click the **Add Repository** badge above (or go to **Settings → Apps → Install app → ⋮ → Repositories** and add `https://github.com/averzicco/ha-usbkiosk`).
2. Install **USB Kiosk** (pulls the prebuilt signed image from GHCR).
3. *(Recommended)* Create a dedicated non-admin, **Local access only** HA user (`kiosk`), log into an incognito tab as `kiosk`, generate a **Long-Lived Access Token**, and paste it into **`ha_token`** in **USB Kiosk → Configuration**.
4. Set **`url`** to your dashboard (e.g. `http://homeassistant.local:8123` or `http://homeassistant.local:8123/dashboard-kiosk/0?kiosk` with HACS `kiosk-mode`).
5. Click **Start** — **Protection Mode stays ON**!

## Example Home Assistant Automations (via MQTT Discovery)

With the default `device_name` (`USB Kiosk Display`) — entity IDs update automatically if you rename the device:

* **Night dimming:** At 22:00 set `number.usb_kiosk_display_brightness` to `4` (dimmest on MIMO); at 07:00 set to `1` (brightest).
* **Motion wake:** When a room motion sensor triggers, turn on `switch.usb_kiosk_display_screen`.
* **Doorbell camera popup:** Set `text.usb_kiosk_display_dashboard_url` to your camera dashboard for 30s, then switch back.

For full configuration options, REST API `curl` examples, and troubleshooting, see [usbkiosk/DOCS.md](usbkiosk/DOCS.md).

## Security & Verification
See [SECURITY.md](SECURITY.md) for verifying published images with `gh attestation verify` or `cosign verify`.
