#!/usr/bin/env bash
set -euo pipefail

export PYTHONUNBUFFERED=1
exec python3 /opt/usbkiosk/usbkiosk.py
