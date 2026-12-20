package touch

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	eviocgabsBase = 0x80184540
	eviocgrab     = 0x40044590
	absX          = 0x00
	absY          = 0x01
	absMTX        = 0x35
	absMTY        = 0x36
	evSyn         = 0x00
	evKey         = 0x01
	evAbs         = 0x03
	btnTouch      = 0x14A
)

var (
	reEvent  = regexp.MustCompile(`Handlers=.*\b(event\d+)\b`)
	reName   = regexp.MustCompile(`N: Name="([^"]+)"`)
	reVidPid = regexp.MustCompile(`Vendor=([0-9a-fA-F]{4})\s+Product=([0-9a-fA-F]{4})`)
)

// EvdevCandidate describes a touchscreen candidate from /proc/bus/input/devices.
type EvdevCandidate struct {
	Path   string
	Name   string
	HasUSB bool
	VID    uint16
	PID    uint16
}

// ParseInputDevices parses /proc/bus/input/devices content and returns the best touch candidate.
func ParseInputDevices(text string) *EvdevCandidate {
	var fallback *EvdevCandidate
	for _, block := range strings.Split(text, "\n\n") {
		m := reEvent.FindStringSubmatch(block)
		if m == nil {
			continue
		}
		name := "unknown"
		if nm := reName.FindStringSubmatch(block); nm != nil {
			name = nm[1]
		}
		cand := &EvdevCandidate{
			Path: "/dev/input/" + m[1],
			Name: name,
		}
		if vm := reVidPid.FindStringSubmatch(block); vm != nil {
			v, err1 := strconv.ParseUint(vm[1], 16, 16)
			p, err2 := strconv.ParseUint(vm[2], 16, 16)
			if err1 == nil && err2 == nil {
				cand.HasUSB = true
				cand.VID = uint16(v)
				cand.PID = uint16(p)
			}
		}
		if strings.Contains(block, "SiS HID Touch") || (cand.HasUSB && cand.VID == 0x266E && cand.PID == 0x0110) {
			return cand
		}
		if fallback == nil && !strings.Contains(name, "vc4-hdmi") &&
			(strings.Contains(block, "Touch") || strings.Contains(block, "PROP=2")) {
			fallback = cand
		}
	}
	return fallback
}

func FindTouchEventDevice() *EvdevCandidate {
	raw, err := os.ReadFile("/proc/bus/input/devices")
	if err != nil {
		return nil
	}
	return ParseInputDevices(string(raw))
}

type inputAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type inputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

func ioctlGetAbs(fd int, axis uintptr) (int, int, error) {
	var info inputAbsInfo
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), eviocgabsBase+axis, uintptr(unsafe.Pointer(&info)))
	if errno != 0 {
		return 0, 0, errno
	}
	return int(info.Minimum), int(info.Maximum), nil
}

func ioctlGrab(fd int, grab uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), eviocgrab, grab)
	if errno != 0 {
		return errno
	}
	return nil
}
