"""Display driver registry."""
from __future__ import annotations

from pathlib import Path

from .base import DisplayDriver
from .dl1x5 import DL1x5Driver


def create_display_driver(
    driver_name: str, vid: int, pid: int, enc_lib_path: Path
) -> DisplayDriver:
    name = (driver_name or "auto").lower()
    if name in ("auto", "dl1x5"):
        return DL1x5Driver(vid=vid, pid=pid, enc_lib_path=enc_lib_path)
    raise ValueError(f"Unsupported display_driver: {driver_name!r}")
