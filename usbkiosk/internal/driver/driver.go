package driver

import (
	"fmt"
	"strings"
)

// DisplayTimings holds VESA/EDID video timings for a display mode.
type DisplayTimings struct {
	Width      int
	Height     int
	HsyncStart int
	HsyncEnd   int
	Htotal     int
	VsyncStart int
	VsyncEnd   int
	Vtotal     int
	PclkKHz    int
}

// DisplayProfile describes a known USB display model.
type DisplayProfile struct {
	Name                   string
	VID                    uint16
	PID                    uint16
	Timings                DisplayTimings
	HIDBrightnessInterface int // -1 if unsupported
	MaxBrightness          int
}

// DisplayDriver is the pluggable interface for userspace display backends.
type DisplayDriver interface {
	Name() string
	Width() int
	Height() int
	Connected() bool
	Blanked() bool
	Brightness() int
	MaxBrightness() int

	Open() bool
	Close()
	SetBlank(blank bool) bool
	SetBrightness(level int) bool
	ForceFullRedraw()
	PushFrame(curr []byte, swapBytes bool) bool
}

// Create instantiates a display driver by name ("auto" or "dl1x5").
func Create(driverName string, vid, pid uint16) (DisplayDriver, error) {
	switch strings.ToLower(strings.TrimSpace(driverName)) {
	case "", "auto", "dl1x5":
		return NewDL1x5Driver(vid, pid), nil
	default:
		return nil, fmt.Errorf("unsupported display_driver: %q", driverName)
	}
}
