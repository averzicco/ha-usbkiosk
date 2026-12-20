package touch

import (
	"context"
	"encoding/binary"
	"log"
	"os"
	"syscall"
	"time"
	"unsafe"

	"github.com/averzicco/ha-usbkiosk/internal/driver"
)

// Forwarder reads touchscreen events (evdev first, then libusb HID fallback)
// and injects pointer/click events into Xvfb via XTest.
type Forwarder struct {
	display    string
	drv        driver.DisplayDriver
	onActivity func()
	onWake     func()
}

func NewForwarder(display string, drv driver.DisplayDriver, onActivity, onWake func()) *Forwarder {
	return &Forwarder{
		display:    display,
		drv:        drv,
		onActivity: onActivity,
		onWake:     onWake,
	}
}

func (f *Forwarder) Run(ctx context.Context) {
	var xtest *XTestClient
	for ctx.Err() == nil && xtest == nil {
		xtest = OpenXTest(f.display)
		if xtest == nil {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if xtest == nil {
		return
	}
	defer xtest.Close()

	var lastErr string
	for ctx.Err() == nil {
		cand := FindTouchEventDevice()
		var usbCandidates []USBPair

		if cand != nil {
			if cand.HasUSB {
				usbCandidates = append(usbCandidates, USBPair{cand.VID, cand.PID})
			}
			if _, err := os.Stat(cand.Path); err == nil {
				err := f.serveEvdev(ctx, cand, xtest)
				if err == nil {
					lastErr = ""
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
					continue
				}
				if err.Error() != lastErr {
					log.Printf("[INFO] touch: cannot open %s (%s): %v — trying pure-userspace libusb HID touch", cand.Path, cand.Name, err)
					lastErr = err.Error()
				}
			}
		}

		for _, discovered := range DiscoverSysfsHIDTouchDevices() {
			dup := false
			for _, c := range usbCandidates {
				if c == discovered {
					dup = true
					break
				}
			}
			if !dup {
				usbCandidates = append(usbCandidates, discovered)
			}
		}

		for _, def := range DefaultTouchDevices {
			dup := false
			for _, c := range usbCandidates {
				if c == def {
					dup = true
					break
				}
			}
			if !dup {
				usbCandidates = append(usbCandidates, def)
			}
		}

		servedUSB := false
		for _, pair := range usbCandidates {
			if ctx.Err() != nil {
				break
			}
			if f.serveUSBHID(ctx, pair.VID, pair.PID, xtest) {
				servedUSB = true
				lastErr = ""
				break
			}
		}

		wait := 3 * time.Second
		if servedUSB {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func scaleCoord(raw, minV, maxV, size int) int {
	if maxV <= minV {
		return 0
	}
	v := (raw - minV) * (size - 1) / (maxV - minV)
	if v < 0 {
		return 0
	}
	if v >= size {
		return size - 1
	}
	return v
}

func (f *Forwarder) serveUSBHID(ctx context.Context, vid, pid uint16, xtest *XTestClient) bool {
	dev := NewUSBHIDDevice(vid, pid)
	if !dev.Open() {
		return false
	}
	defer dev.Close()

	minX, maxX := dev.Layout.X.LogicalMin, dev.Layout.X.LogicalMax
	if maxX <= minX {
		minX, maxX = 0, 4095
	}
	minY, maxY := dev.Layout.Y.LogicalMin, dev.Layout.Y.LogicalMax
	if maxY <= minY {
		minY, maxY = 0, 4095
	}

	touchDown := false
	swallowUntilUp := false

	for ctx.Err() == nil {
		tip, rawX, rawY, ok, err := dev.ReadEvent(200)
		if err != nil {
			log.Printf("[WARN] touch: USB HID %04x:%04x disconnected: %v", vid, pid, err)
			break
		}
		if !ok {
			continue
		}

		f.onActivity()
		curX := scaleCoord(rawX, minX, maxX, f.drv.Width())
		curY := scaleCoord(rawY, minY, maxY, f.drv.Height())

		if f.drv.Blanked() {
			if tip {
				f.onWake()
				swallowUntilUp = true
			}
			continue
		}
		if swallowUntilUp {
			if !tip {
				swallowUntilUp = false
			}
			continue
		}

		xtest.Move(curX, curY)
		if tip != touchDown {
			touchDown = tip
			xtest.Button(1, touchDown)
		}
		xtest.Flush()
	}
	return true
}

func (f *Forwarder) serveEvdev(ctx context.Context, cand *EvdevCandidate, xtest *XTestClient) error {
	fd, err := syscall.Open(cand.Path, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)

	if err := ioctlGrab(fd, 1); err == nil {
		log.Printf("[INFO] touch: grabbed %s (%s) exclusively", cand.Path, cand.Name)
		defer ioctlGrab(fd, 0)
	}

	minX, maxX, err1 := ioctlGetAbs(fd, absX)
	minY, maxY, err2 := ioctlGetAbs(fd, absY)
	if err1 != nil || err2 != nil {
		minX, maxX, _ = ioctlGetAbs(fd, absMTX)
		minY, maxY, _ = ioctlGetAbs(fd, absMTY)
	}
	if maxX <= minX {
		minX, maxX = 0, 4095
	}
	if maxY <= minY {
		minY, maxY = 0, 4095
	}
	log.Printf("[INFO] touch: evdev axes X=[%d..%d], Y=[%d..%d]", minX, maxX, minY, maxY)

	evSize := int(unsafe.Sizeof(inputEvent{}))
	buf := make([]byte, evSize*32)
	curX, curY := f.drv.Width()/2, f.drv.Height()/2
	touchDown := false
	hasPendingDown := false
	pendingDown := false
	moved := false
	swallowUntilUp := false

	for ctx.Err() == nil {
		n, err := syscall.Read(fd, buf)
		if err != nil {
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				time.Sleep(15 * time.Millisecond)
				continue
			}
			log.Printf("[WARN] touch: evdev %s disconnected: %v", cand.Path, err)
			return nil
		}
		if n <= 0 {
			return nil
		}

		f.onActivity()
		w, h := f.drv.Width(), f.drv.Height()
		for off := 0; off+evSize <= n; off += evSize {
			etype := binary.LittleEndian.Uint16(buf[off+16 : off+18])
			code := binary.LittleEndian.Uint16(buf[off+18 : off+20])
			val := int(int32(binary.LittleEndian.Uint32(buf[off+20 : off+24])))

			switch etype {
			case evAbs:
				if code == absX || code == absMTX {
					curX = scaleCoord(val, minX, maxX, w)
					moved = true
				} else if code == absY || code == absMTY {
					curY = scaleCoord(val, minY, maxY, h)
					moved = true
				}
			case evKey:
				if code == btnTouch {
					pendingDown = val != 0
					hasPendingDown = true
				}
			case evSyn:
				if code == 0 {
					if f.drv.Blanked() {
						if hasPendingDown && pendingDown {
							f.onWake()
							swallowUntilUp = true
						}
						hasPendingDown = false
						moved = false
						continue
					}
					if swallowUntilUp {
						if hasPendingDown && !pendingDown {
							swallowUntilUp = false
						}
						hasPendingDown = false
						moved = false
						continue
					}
					if moved {
						xtest.Move(curX, curY)
						moved = false
					}
					if hasPendingDown && pendingDown != touchDown {
						touchDown = pendingDown
						xtest.Button(1, touchDown)
					}
					hasPendingDown = false
					xtest.Flush()
				}
			}
		}
	}
	return nil
}
