# Changelog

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
