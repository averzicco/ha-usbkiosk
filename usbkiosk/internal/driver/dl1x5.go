package driver

/*
#cgo pkg-config: libusb-1.0
#include <libusb-1.0/libusb.h>

static libusb_device_handle *open_dl_device(libusb_context *ctx, uint16_t vid, uint16_t pid, uint16_t *found_pid) {
    if (pid != 0) {
        *found_pid = pid;
        return libusb_open_device_with_vid_pid(ctx, vid, pid);
    }
    libusb_device **list = NULL;
    ssize_t cnt = libusb_get_device_list(ctx, &list);
    if (cnt < 0 || !list) {
        return NULL;
    }
    libusb_device_handle *handle = NULL;
    for (ssize_t i = 0; i < cnt; i++) {
        struct libusb_device_descriptor desc;
        if (libusb_get_device_descriptor(list[i], &desc) == 0 && desc.idVendor == vid) {
            if (libusb_open(list[i], &handle) == 0 && handle != NULL) {
                *found_pid = desc.idProduct;
                break;
            }
        }
    }
    libusb_free_device_list(list, 1);
    return handle;
}
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"log"
	"sync"
	"unsafe"
)

const dl1x5EPOut = 0x01

var stdChannelKey = []byte{
	0x57, 0xCD, 0xDC, 0xA7, 0x1C, 0x88, 0x5E, 0x15,
	0x60, 0xFE, 0xC6, 0x97, 0x16, 0x3D, 0x47, 0xF2,
}

var mimoVueHDTimings = DisplayTimings{
	Width:      1280,
	Height:     800,
	HsyncStart: 1300,
	HsyncEnd:   1330,
	Htotal:     1440,
	VsyncStart: 803,
	VsyncEnd:   808,
	Vtotal:     823,
	PclkKHz:    71090,
}

type usbKey struct {
	vid uint16
	pid uint16
}

var knownProfiles = map[usbKey]DisplayProfile{
	{0x17E9, 0x416D}: {
		Name:                   "MIMO VUE HD (UM-1080CP-B)",
		VID:                    0x17E9,
		PID:                    0x416D,
		Timings:                mimoVueHDTimings,
		HIDBrightnessInterface: 1,
		MaxBrightness:          4,
	},
}

func lfsr16(actualCount int) uint16 {
	lv := uint32(0xFFFF)
	count := actualCount & 0xFFFF
	for count > 0 {
		bit := ((lv >> 15) ^ (lv >> 4) ^ (lv >> 2) ^ (lv >> 1)) & 1
		lv = ((lv << 1) | bit) & 0xFFFF
		count--
	}
	return uint16(lv)
}

func setReg(buf *[]byte, reg, val byte) {
	*buf = append(*buf, 0xAF, 0x20, reg, val)
}

func setReg16(buf *[]byte, reg byte, val uint16) {
	setReg(buf, reg, byte((val>>8)&0xFF))
	setReg(buf, reg+1, byte(val&0xFF))
}

func setReg16LE(buf *[]byte, reg byte, val uint16) {
	setReg(buf, reg, byte(val&0xFF))
	setReg(buf, reg+1, byte((val>>8)&0xFF))
}

func setRegLFSR16(buf *[]byte, reg byte, val int) {
	setReg16(buf, reg, lfsr16(val))
}

func parseEDIDDTD(edid []byte) *DisplayTimings {
	if len(edid) < 72 {
		return nil
	}
	hdr := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	for i := range hdr {
		if edid[i] != hdr[i] {
			return nil
		}
	}
	pclk := int(binary.LittleEndian.Uint16(edid[54:56])) * 10
	if pclk == 0 {
		return nil
	}
	hact := int(edid[56]) | (int(edid[58]&0xF0) << 4)
	hblank := int(edid[57]) | (int(edid[58]&0x0F) << 8)
	vact := int(edid[59]) | (int(edid[61]&0xF0) << 4)
	vblank := int(edid[60]) | (int(edid[61]&0x0F) << 8)
	hso := int(edid[62]) | (int(edid[65]&0xC0) << 2)
	hsw := int(edid[63]) | (int(edid[65]&0x30) << 4)
	vso := int(edid[64]>>4) | (int(edid[65]&0x0C) << 2)
	vsw := int(edid[64]&0x0F) | (int(edid[65]&0x03) << 4)
	if hact < 320 || vact < 240 {
		return nil
	}
	return &DisplayTimings{
		Width:      hact,
		Height:     vact,
		HsyncStart: hact + hso,
		HsyncEnd:   hact + hso + hsw,
		Htotal:     hact + hblank,
		VsyncStart: vact + vso,
		VsyncEnd:   vact + vso + vsw,
		Vtotal:     vact + vblank,
		PclkKHz:    pclk,
	}
}

func buildModesetPacket(t DisplayTimings) []byte {
	var buf []byte
	setReg(&buf, 0xFF, 0x00)
	setReg(&buf, 0x00, 0x00) // 16-bit RGB565
	setReg(&buf, 0x20, 0x00)
	setReg(&buf, 0x21, 0x00)
	setReg(&buf, 0x22, 0x00)
	base8 := t.Width * t.Height * 2
	setReg(&buf, 0x26, byte((base8>>16)&0xFF))
	setReg(&buf, 0x27, byte((base8>>8)&0xFF))
	setReg(&buf, 0x28, byte(base8&0xFF))

	xds := t.Htotal - t.HsyncStart
	xde := xds + t.Width
	yds := t.Vtotal - t.VsyncStart
	yde := yds + t.Height

	setRegLFSR16(&buf, 0x01, xds)
	setRegLFSR16(&buf, 0x03, xde)
	setRegLFSR16(&buf, 0x05, yds)
	setRegLFSR16(&buf, 0x07, yde)
	setRegLFSR16(&buf, 0x09, t.Htotal-1)
	setRegLFSR16(&buf, 0x0B, 1)
	setRegLFSR16(&buf, 0x0D, t.HsyncEnd-t.HsyncStart+1)
	setReg16(&buf, 0x0F, uint16(t.Width))
	setRegLFSR16(&buf, 0x11, t.Vtotal-1)
	setRegLFSR16(&buf, 0x13, 0)
	setRegLFSR16(&buf, 0x15, t.VsyncEnd-t.VsyncStart)
	setReg16(&buf, 0x17, uint16(t.Height))
	setReg16LE(&buf, 0x1B, uint16(t.PclkKHz/5))
	setReg(&buf, 0x1F, 0x00) // Unblank
	setReg(&buf, 0xFF, 0xFF) // Commit
	buf = append(buf, 0xAF, 0xA0)
	return buf
}

func buildBlankPacket(blank bool) []byte {
	var buf []byte
	setReg(&buf, 0xFF, 0x00)
	if blank {
		setReg(&buf, 0x1F, 0x04)
	} else {
		setReg(&buf, 0x1F, 0x00)
	}
	setReg(&buf, 0xFF, 0xFF)
	buf = append(buf, 0xAF, 0xA0)
	return buf
}

// buildSolidBlackPacket encodes a full width*height RGB565 black frame using
// DisplayLink DL-1x5 RL16 (0xAF 0x69) commands so panels that ignore reg 0x1F=0x04
// still go completely black instead of freezing the last image.
func buildSolidBlackPacket(width, height int) []byte {
	if width <= 0 || height <= 0 {
		return nil
	}
	totalPixels := width * height
	var buf []byte
	for px := 0; px < totalPixels; {
		run := totalPixels - px
		if run > 255 {
			run = 255
		}
		addr := uint32(px * 2)
		buf = append(buf,
			0xAF, 0x69,
			byte((addr>>16)&0xFF),
			byte((addr>>8)&0xFF),
			byte(addr&0xFF),
			byte(run),
			byte(run), 0x00, 0x00,
		)
		px += run
	}
	buf = append(buf, 0xAF, 0xA0)
	return buf
}

// DL1x5Driver drives DisplayLink DL-1x5 USB displays purely in userspace via libusb-1.0.
type DL1x5Driver struct {
	mu           sync.Mutex
	vid, pid     uint16
	profile      DisplayProfile
	timings      DisplayTimings
	connected    bool
	blanked      bool
	brightness   int
	hidClaimed   bool
	lastOpenWarn bool

	ctx    *C.libusb_context
	handle *C.libusb_device_handle

	prevBuf []byte
	outBuf  []byte
}

func NewDL1x5Driver(vid, pid uint16) *DL1x5Driver {
	prof, ok := knownProfiles[usbKey{vid, pid}]
	if !ok {
		prof = DisplayProfile{
			Name:                   fmt.Sprintf("DisplayLink DL-1x5 (%04x:%04x)", vid, pid),
			VID:                    vid,
			PID:                    pid,
			Timings:                mimoVueHDTimings,
			HIDBrightnessInterface: 1,
			MaxBrightness:          4,
		}
	}
	fbBytes := prof.Timings.Width * prof.Timings.Height * 2
	d := &DL1x5Driver{
		vid:        vid,
		pid:        pid,
		profile:    prof,
		timings:    prof.Timings,
		brightness: prof.MaxBrightness,
		prevBuf:    make([]byte, fbBytes),
		outBuf:     make([]byte, 256*1024),
	}
	d.fillPrevDirtyLocked()
	return d
}

func (d *DL1x5Driver) fillPrevDirtyLocked() {
	for i := range d.prevBuf {
		d.prevBuf[i] = 0xAA
	}
}

func (d *DL1x5Driver) Name() string       { return d.profile.Name }
func (d *DL1x5Driver) Width() int         { d.mu.Lock(); defer d.mu.Unlock(); return d.timings.Width }
func (d *DL1x5Driver) Height() int        { d.mu.Lock(); defer d.mu.Unlock(); return d.timings.Height }
func (d *DL1x5Driver) Connected() bool    { d.mu.Lock(); defer d.mu.Unlock(); return d.connected }
func (d *DL1x5Driver) Blanked() bool      { d.mu.Lock(); defer d.mu.Unlock(); return d.blanked }
func (d *DL1x5Driver) Brightness() int    { d.mu.Lock(); defer d.mu.Unlock(); return d.brightness }
func (d *DL1x5Driver) MaxBrightness() int { return d.profile.MaxBrightness }

func (d *DL1x5Driver) sendBulkLocked(data []byte, timeoutMs uint) int {
	if len(data) == 0 {
		return 0
	}
	var transferred C.int
	rc := C.libusb_bulk_transfer(
		d.handle,
		C.uchar(dl1x5EPOut),
		(*C.uchar)(unsafe.Pointer(&data[0])),
		C.int(len(data)),
		&transferred,
		C.uint(timeoutMs),
	)
	return int(rc)
}

func (d *DL1x5Driver) readEDIDLocked() []byte {
	edid := make([]byte, 128)
	var rx [2]byte
	for i := 0; i < 128; i++ {
		rc := C.libusb_control_transfer(
			d.handle,
			0xC0,
			0x02,
			C.uint16_t(i<<8),
			0xA1,
			(*C.uchar)(unsafe.Pointer(&rx[0])),
			2,
			500,
		)
		if int(rc) < 2 {
			return nil
		}
		edid[i] = rx[1]
	}
	return edid
}

func (d *DL1x5Driver) Open() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()

	if C.libusb_init(&d.ctx) != 0 {
		return false
	}
	var foundPID C.uint16_t
	h := C.open_dl_device(d.ctx, C.uint16_t(d.vid), C.uint16_t(d.pid), &foundPID)
	if h == nil {
		if !d.lastOpenWarn {
			if d.pid == 0 {
				log.Printf("[INFO] dl1x5: waiting for any DisplayLink USB display (%04x:*) (not connected or permission denied)", d.vid)
			} else {
				log.Printf("[INFO] dl1x5: waiting for USB display %04x:%04x (not connected or permission denied)", d.vid, d.pid)
			}
			d.lastOpenWarn = true
		}
		C.libusb_exit(d.ctx)
		d.ctx = nil
		return false
	}
	actualPID := uint16(foundPID)
	if d.pid == 0 && actualPID != 0 {
		if prof, ok := knownProfiles[usbKey{d.vid, actualPID}]; ok {
			d.profile = prof
			d.timings = prof.Timings
		} else {
			d.profile.Name = fmt.Sprintf("DisplayLink DL-1x5 (%04x:%04x)", d.vid, actualPID)
			d.profile.PID = actualPID
		}
	}
	d.lastOpenWarn = false
	d.handle = h

	if C.libusb_kernel_driver_active(h, 0) == 1 {
		if rc := C.libusb_detach_kernel_driver(h, 0); rc != 0 {
			log.Printf("[ERROR] dl1x5: detach kernel driver interface 0 failed: rc=%d", int(rc))
			d.closeLocked()
			return false
		}
		log.Printf("[INFO] dl1x5: detached kernel driver from interface 0")
	}

	if rc := C.libusb_claim_interface(h, 0); rc != 0 {
		log.Printf("[ERROR] dl1x5: claim interface 0 failed: rc=%d", int(rc))
		d.closeLocked()
		return false
	}

	if _, known := knownProfiles[usbKey{d.vid, actualPID}]; !known {
		if edid := d.readEDIDLocked(); edid != nil {
			if parsed := parseEDIDDTD(edid); parsed != nil {
				d.timings = *parsed
				d.prevBuf = make([]byte, parsed.Width*parsed.Height*2)
				log.Printf("[INFO] dl1x5: detected EDID mode %dx%d @ %d kHz", parsed.Width, parsed.Height, parsed.PclkKHz)
			}
		}
	}

	rc := C.libusb_control_transfer(
		h, 0x40, 0x12, 0x0000, 0x0000,
		(*C.uchar)(unsafe.Pointer(&stdChannelKey[0])),
		C.uint16_t(len(stdChannelKey)),
		1000,
	)
	if int(rc) < 0 {
		log.Printf("[ERROR] dl1x5: channel select failed: rc=%d", int(rc))
		d.closeLocked()
		return false
	}

	modeset := buildModesetPacket(d.timings)
	if rc := d.sendBulkLocked(modeset, 2000); rc != 0 {
		log.Printf("[ERROR] dl1x5: modeset failed: rc=%d", rc)
		d.closeLocked()
		return false
	}

	if hidIf := d.profile.HIDBrightnessInterface; hidIf >= 0 {
		if C.libusb_kernel_driver_active(h, C.int(hidIf)) == 1 {
			C.libusb_detach_kernel_driver(h, C.int(hidIf))
		}
		if C.libusb_claim_interface(h, C.int(hidIf)) == 0 {
			d.hidClaimed = true
			log.Printf("[INFO] dl1x5: claimed HID Monitor Control (interface %d)", hidIf)
		}
	}

	d.connected = true
	d.blanked = false
	d.fillPrevDirtyLocked()
	log.Printf("[INFO] dl1x5: connected %s (%dx%d@60Hz)", d.profile.Name, d.timings.Width, d.timings.Height)
	return true
}

func (d *DL1x5Driver) closeLocked() {
	d.connected = false
	if d.handle != nil {
		if d.hidClaimed && d.profile.HIDBrightnessInterface >= 0 {
			C.libusb_release_interface(d.handle, C.int(d.profile.HIDBrightnessInterface))
			d.hidClaimed = false
		}
		C.libusb_release_interface(d.handle, 0)
		C.libusb_close(d.handle)
		d.handle = nil
	}
	if d.ctx != nil {
		C.libusb_exit(d.ctx)
		d.ctx = nil
	}
}

func (d *DL1x5Driver) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
}

func (d *DL1x5Driver) SetBlank(blank bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.connected {
		return false
	}
	if blank {
		// Push a solid black RLE frame first so panels that ignore reg 0x1F=0x04
		// actually turn black instead of freezing the previous image.
		blackPkt := buildSolidBlackPacket(d.timings.Width, d.timings.Height)
		const chunk = 64 * 1024
		for off := 0; off < len(blackPkt); off += chunk {
			end := off + chunk
			if end > len(blackPkt) {
				end = len(blackPkt)
			}
			if rc := d.sendBulkLocked(blackPkt[off:end], 2000); rc != 0 {
				log.Printf("[WARN] dl1x5: black-frame transfer failed (rc=%d); disconnecting", rc)
				d.closeLocked()
				return false
			}
		}
	}
	pkt := buildBlankPacket(blank)
	if rc := d.sendBulkLocked(pkt, 2000); rc != 0 {
		log.Printf("[WARN] dl1x5: blank transfer failed (rc=%d); disconnecting", rc)
		d.closeLocked()
		return false
	}
	d.blanked = blank
	if blank {
		log.Printf("[INFO] dl1x5: hardware blank -> OFF (black frame sent)")
	} else {
		d.fillPrevDirtyLocked()
		log.Printf("[INFO] dl1x5: hardware blank -> ON")
	}
	return true
}

func (d *DL1x5Driver) SetBrightness(level int) bool {
	if level < 0 {
		level = 0
	} else if level > d.profile.MaxBrightness {
		level = d.profile.MaxBrightness
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.connected || !d.hidClaimed {
		return false
	}
	payload := byte(level)
	rc := C.libusb_control_transfer(
		d.handle,
		0x21,
		0x09,
		0x0300,
		C.uint16_t(d.profile.HIDBrightnessInterface),
		(*C.uchar)(unsafe.Pointer(&payload)),
		1,
		1000,
	)
	if int(rc) < 0 {
		log.Printf("[WARN] dl1x5: HID brightness transfer failed: rc=%d", int(rc))
		return false
	}
	d.brightness = level
	log.Printf("[INFO] dl1x5: HID brightness -> %d/%d", level, d.profile.MaxBrightness)
	return true
}

func (d *DL1x5Driver) ForceFullRedraw() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fillPrevDirtyLocked()
}

func (d *DL1x5Driver) PushFrame(curr []byte, swapBytes bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.connected || d.blanked {
		return d.connected
	}
	for {
		n := DiffEncode(d.prevBuf, curr, d.timings.Width, d.timings.Height, swapBytes, d.outBuf)
		if n == 0 {
			return true
		}
		if rc := d.sendBulkLocked(d.outBuf[:n], 2000); rc != 0 {
			log.Printf("[WARN] dl1x5: USB bulk transfer failed (rc=%d); will reconnect", rc)
			d.closeLocked()
			return false
		}
		if n < len(d.outBuf)-1024 {
			return true
		}
	}
}
