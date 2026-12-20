"""Base interface for pluggable userspace display drivers."""
from __future__ import annotations

from abc import ABC, abstractmethod
from dataclasses import dataclass


@dataclass(frozen=True)
class DisplayTimings:
    width: int
    height: int
    hsync_start: int
    hsync_end: int
    htotal: int
    vsync_start: int
    vsync_end: int
    vtotal: int
    pclk_khz: int


@dataclass(frozen=True)
class DisplayProfile:
    name: str
    vid: int
    pid: int
    timings: DisplayTimings
    hid_brightness_interface: int | None = None
    max_brightness: int = 4


class DisplayDriver(ABC):
    """Abstract display backend so future USB/userspace displays can plug in cleanly."""

    @property
    @abstractmethod
    def name(self) -> str:
        ...

    @property
    @abstractmethod
    def width(self) -> int:
        ...

    @property
    @abstractmethod
    def height(self) -> int:
        ...

    @property
    @abstractmethod
    def connected(self) -> bool:
        ...

    @property
    @abstractmethod
    def blanked(self) -> bool:
        ...

    @property
    @abstractmethod
    def brightness(self) -> int:
        ...

    @property
    @abstractmethod
    def max_brightness(self) -> int:
        ...

    @abstractmethod
    def open(self) -> bool:
        """Open and initialize the physical display. Returns True on success."""
        ...

    @abstractmethod
    def close(self) -> None:
        """Release hardware handles cleanly."""
        ...

    @abstractmethod
    def set_blank(self, blank: bool) -> bool:
        """Hardware blank (sleep) or unblank (wake) the display."""
        ...

    @abstractmethod
    def set_brightness(self, level: int) -> bool:
        """Set display backlight brightness (0..max_brightness)."""
        ...

    @abstractmethod
    def force_full_redraw(self) -> None:
        """Mark the entire framebuffer dirty so the next push_frame redraws everything."""
        ...

    @abstractmethod
    def push_frame(self, curr_ptr: int, swap_bytes: int) -> bool:
        """Push dirty pixels from curr_ptr (RGB565 framebuffer). Returns False on I/O error."""
        ...
