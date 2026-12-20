package touch

/*
#cgo pkg-config: libusb-1.0
#include <libusb-1.0/libusb.h>
*/
import "C"

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"unsafe"

	"github.com/averzicco/ha-usbkiosk/internal/config"
)

type USBPair struct {
	VID uint16
	PID uint16
}

var DefaultTouchDevices = []USBPair{
	{VID: 0x266E, PID: 0x0110}, // MultimediaLink / SiS HID Touch Controller (MIMO VUE HD)
}

var reSysfsHID = regexp.MustCompile(`[0-9A-Fa-f]{4}:([0-9A-Fa-f]{4}):([0-9A-Fa-f]{4})\.[0-9A-Fa-f]{4}$`)

// DiscoverSysfsHIDTouchDevices scans /sys/bus/hid/devices/* without touching USB,
// returning any HID device whose report descriptor parses as a Digitizer Touch Screen.
func DiscoverSysfsHIDTouchDevices() []USBPair {
	entries, err := filepath.Glob("/sys/bus/hid/devices/*/report_descriptor")
	if err != nil {
		return nil
	}
	var out []USBPair
	seen := map[USBPair]bool{}
	for _, p := range entries {
		dir := filepath.Base(filepath.Dir(p))
		m := reSysfsHID.FindStringSubmatch(dir)
		if m == nil {
			continue
		}
		v, err1 := strconv.ParseUint(m[1], 16, 16)
		pid, err2 := strconv.ParseUint(m[2], 16, 16)
		if err1 != nil || err2 != nil {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil || ParseHIDTouchDescriptor(raw) == nil {
			continue
		}
		pair := USBPair{VID: uint16(v), PID: uint16(pid)}
		if !seen[pair] {
			seen[pair] = true
			out = append(out, pair)
		}
	}
	return out
}

// USBHIDDevice reads touch reports directly over libusb-1.0.
type USBHIDDevice struct {
	VID    uint16
	PID    uint16
	Layout *ReportLayout
	EPIn   byte
	MaxPkt int

	ctx            *C.libusb_context
	handle         *C.libusb_device_handle
	detachedKernel bool
}

func NewUSBHIDDevice(vid, pid uint16) *USBHIDDevice {
	return &USBHIDDevice{
		VID:    vid,
		PID:    pid,
		EPIn:   0x81,
		MaxPkt: 64,
	}
}

func (d *USBHIDDevice) cachePaths() []string {
	fname := fmt.Sprintf("touch_layout_%04x_%04x.json", d.VID, d.PID)
	return []string{
		filepath.Join(config.DataDir(), fname),
		filepath.Join("/tmp", fname),
	}
}

func (d *USBHIDDevice) loadCachedLayout() *ReportLayout {
	for _, p := range d.cachePaths() {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var l ReportLayout
		if json.Unmarshal(raw, &l) == nil && l.X.BitSize > 0 && l.Y.BitSize > 0 {
			return &l
		}
	}
	return nil
}

func (d *USBHIDDevice) saveCachedLayout(l *ReportLayout) {
	raw, err := json.Marshal(l)
	if err != nil {
		return
	}
	for _, p := range d.cachePaths() {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			continue
		}
		if os.WriteFile(p, raw, 0o644) == nil {
			return
		}
	}
}

func (d *USBHIDDevice) readSysfsDescriptor() []byte {
	pattern := fmt.Sprintf("/sys/bus/hid/devices/*%04X:%04X*/report_descriptor", d.VID, d.PID)
	matches, _ := filepath.Glob(pattern)
	for _, p := range matches {
		data, err := os.ReadFile(p)
		if err == nil && len(data) > 0 {
			log.Printf("[INFO] usb_hid_touch: read %d-byte HID descriptor from %s", len(data), p)
			return data
		}
	}
	return nil
}

func (d *USBHIDDevice) readConfigInfo() (int, byte, int) {
	var hdr [9]byte
	n := C.libusb_control_transfer(
		d.handle, 0x80, 0x06, 0x0200, 0,
		(*C.uchar)(unsafe.Pointer(&hdr[0])), 9, 1000,
	)
	if int(n) < 4 {
		return 0, 0, 0
	}
	totalLen := int(binary.LittleEndian.Uint16(hdr[2:4]))
	if totalLen < 9 || totalLen > 4096 {
		return 0, 0, 0
	}
	full := make([]byte, totalLen)
	n2 := C.libusb_control_transfer(
		d.handle, 0x80, 0x06, 0x0200, 0,
		(*C.uchar)(unsafe.Pointer(&full[0])), C.uint16_t(totalLen), 1000,
	)
	if int(n2) <= 0 {
		return 0, 0, 0
	}
	return ParseHIDConfigDescriptor(full[:int(n2)])
}

func (d *USBHIDDevice) Open() bool {
	d.Close()

	// Read sysfs HID report descriptor BEFORE detaching kernel HID driver.
	sysfsDesc := d.readSysfsDescriptor()

	if C.libusb_init(&d.ctx) != 0 {
		return false
	}
	h := C.libusb_open_device_with_vid_pid(d.ctx, C.uint16_t(d.VID), C.uint16_t(d.PID))
	if h == nil {
		C.libusb_exit(d.ctx)
		d.ctx = nil
		return false
	}
	d.handle = h

	if C.libusb_kernel_driver_active(h, 0) == 1 {
		if rc := C.libusb_detach_kernel_driver(h, 0); rc != 0 {
			log.Printf("[WARN] usb_hid_touch: detach kernel HID driver on %04x:%04x failed: rc=%d", d.VID, d.PID, int(rc))
			d.Close()
			return false
		}
		d.detachedKernel = true
	}

	if rc := C.libusb_claim_interface(h, 0); rc != 0 {
		log.Printf("[WARN] usb_hid_touch: claim interface 0 on %04x:%04x failed: rc=%d", d.VID, d.PID, int(rc))
		d.Close()
		return false
	}

	exactLen, epIn, maxPkt := d.readConfigInfo()
	if epIn != 0 {
		d.EPIn = epIn
	}
	if maxPkt > 0 {
		d.MaxPkt = maxPkt
	}

	var layout *ReportLayout
	if len(sysfsDesc) > 0 {
		layout = ParseHIDTouchDescriptor(sysfsDesc)
	}
	if layout == nil {
		layout = d.loadCachedLayout()
	}
	if layout == nil {
		candidates := []int{}
		if exactLen > 0 {
			candidates = append(candidates, exactLen)
		}
		for _, fb := range []int{512, 256, 1024} {
			if fb != exactLen {
				candidates = append(candidates, fb)
			}
		}
		for _, reqLen := range candidates {
			buf := make([]byte, reqLen)
			n := C.libusb_control_transfer(
				h, 0x81, 0x06, 0x2200, 0,
				(*C.uchar)(unsafe.Pointer(&buf[0])), C.uint16_t(reqLen), 2000,
			)
			if int(n) > 0 {
				if parsed := ParseHIDTouchDescriptor(buf[:int(n)]); parsed != nil {
					layout = parsed
					break
				}
			}
		}
	}

	if layout == nil {
		log.Printf("[WARN] usb_hid_touch: could not obtain HID touch descriptor for %04x:%04x", d.VID, d.PID)
		d.Close()
		return false
	}

	d.saveCachedLayout(layout)
	d.Layout = layout
	log.Printf(
		"[INFO] usb_hid_touch: opened %04x:%04x via libusb (ep=0x%02x, max_pkt=%d, report_id=%d, X=[%d..%d], Y=[%d..%d])",
		d.VID, d.PID, d.EPIn, d.MaxPkt, layout.ReportID,
		layout.X.LogicalMin, layout.X.LogicalMax,
		layout.Y.LogicalMin, layout.Y.LogicalMax,
	)
	return true
}

// ReadEvent blocks up to timeoutMs for a touch report.
// Returns (tip, x, y, hasEvent, err). On timeout, hasEvent is false and err is nil.
func (d *USBHIDDevice) ReadEvent(timeoutMs uint) (bool, int, int, bool, error) {
	if d.handle == nil || d.Layout == nil {
		return false, 0, 0, false, fmt.Errorf("device not open")
	}
	buf := make([]byte, d.MaxPkt)
	var transferred C.int
	rc := C.libusb_interrupt_transfer(
		d.handle,
		C.uchar(d.EPIn),
		(*C.uchar)(unsafe.Pointer(&buf[0])),
		C.int(len(buf)),
		&transferred,
		C.uint(timeoutMs),
	)
	if int(rc) == -7 { // LIBUSB_ERROR_TIMEOUT
		return false, 0, 0, false, nil
	}
	if int(rc) != 0 {
		return false, 0, 0, false, fmt.Errorf("libusb_interrupt_transfer failed: rc=%d", int(rc))
	}
	tip, x, y, ok := DecodeTouchPacket(d.Layout, buf[:int(transferred)])
	return tip, x, y, ok, nil
}

func (d *USBHIDDevice) Close() {
	if d.handle != nil {
		C.libusb_release_interface(d.handle, 0)
		if d.detachedKernel {
			C.libusb_attach_kernel_driver(d.handle, 0)
			d.detachedKernel = false
		}
		C.libusb_close(d.handle)
		d.handle = nil
	}
	if d.ctx != nil {
		C.libusb_exit(d.ctx)
		d.ctx = nil
	}
}
