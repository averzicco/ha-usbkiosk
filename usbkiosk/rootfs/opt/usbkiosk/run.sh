#!/usr/bin/with-contenv bash
set -euo pipefail

export PYTHONUNBUFFERED=1
exec python3 /opt/usbkiosk/usbkiosk.py
