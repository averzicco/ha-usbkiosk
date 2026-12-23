# Changelog

## 0.4.3
- Mark `Screen` and `Brightness` MQTT Discovery entities as `unavailable` when no USB display is connected (`availability_mode: "all"` requiring both app `online` and `usb_connected == ON`), while keeping `USB Display Connected` online to report disconnection.

## 0.4.2
- Add configurable `idle_dim_opacity` (default `0.7`) software black overlay in Chromium via CDP (`pointer-events:none`) that stacks on top of hardware HID dimming for deeper dimming on panels with coarse backlight steps.
- Push a solid-black DL-1x5 RL16 frame before sending `reg 0x1F = 0x04` on `SetBlank(true)` so panels that ignore sync powerdown turn black instead of freezing the last image; force a full redraw on wake.

## 0.4.1
- Add Home Assistant UI translations (`usbkiosk/translations/en.yaml`) for all configuration options and the optional `8765/tcp` REST API port mapping.
- Expand `DOCS.md` with Quick Start (`ha_token` setup), hardware compatibility notes, missing MQTT options, REST API `curl` examples, example automations, and Troubleshooting.
- Remove redundant `api_port` option from `config.yaml` (external port mapping is managed by the Home Assistant Network tab; container bind port defaults to `8765`).
- Tag MQTT Discovery entities with `entity_category` (`diagnostic` for USB connection, `config` for reload and URL) and remove stale `sw_version` fallback.
- Resolve all CodeQL security and quality findings (log-injection sanitization in `chromium.go`, read-only Xvfb framebuffer open in `main.go`, HID parser check simplification).
- Unify evdev and USB HID tap-to-wake logic in `touch.TouchState`, add fuzz tests for HID/EDID parsers, `staticcheck`, container runtime smoke test, and in-process virtual DL-1x5 display + XTest touch E2E tests.

## 0.4.0
- Auto-detect any DisplayLink DL-1x5 display (`17e9:*`, leave `usb_pid` empty) and any standard USB HID Digitizer touchscreen via sysfs report descriptor scanning.
- Eliminate CodeQL `go/unsafe-quoting` alert by using base64 `atob(...)` for `ha_token` injection.
- Add Home Assistant App Store `icon.png` and `logo.png`, Hardware Compatibility issue template, one-click HA install badge, and automated GitHub Releases on version tags.

## 0.3.2
- Enable prebuilt multi-arch GHCR images (`ghcr.io/averzicco/ha-usbkiosk-{arch}`) so Home Assistant OS pulls signed images directly without local builds.
- Add keyless Sigstore Cosign container signing, GitHub SLSA Build Provenance attestations, and SPDX SBOMs on every published image.
- Add `go vet`, `go test -race`, and `govulncheck` to CI.

## 0.3.1
- Harden REST API: host LAN port `8765/tcp` disabled by default (`null`), optional Bearer `api_token` authentication, and strict `http://`/`https://` URL scheme validation for both REST and MQTT.
- Remove unused `/dev/input` device mapping from `config.yaml` (touch runs via `libusb` under Protection Mode).
- Add CodeQL (Go + GitHub Actions) and Dependabot (7-day cooldown + grouped PRs).

## 0.3.0
- Full rewrite in Go: single compiled binary (`/usr/local/bin/usbkiosk`) with pure-Go DisplayLink DL-1x5 dirty-span + RLE encoder and no Python runtime in the container image.

## 0.2.0
- Add configurable `dark_mode`, `hide_cursor` (`unclutter`), `idle_dim_seconds`, `idle_dim_brightness`, and `invert_brightness`.

## 0.1.9
- Auto-detect USB HID Interrupt IN endpoint and `wMaxPacketSize`, persist touch descriptor cache in `/data/`, and re-attach host kernel HID driver on clean exit.
