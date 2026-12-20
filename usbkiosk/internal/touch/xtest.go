package touch

/*
#cgo pkg-config: x11 xtst
#include <stdlib.h>
#include <X11/Xlib.h>
#include <X11/extensions/XTest.h>
*/
import "C"

import "unsafe"

// XTestClient injects mouse motion and button clicks into an Xvfb display.
type XTestClient struct {
	dpy *C.Display
}

func OpenXTest(display string) *XTestClient {
	cs := C.CString(display)
	defer C.free(unsafe.Pointer(cs))
	dpy := C.XOpenDisplay(cs)
	if dpy == nil {
		return nil
	}
	return &XTestClient{dpy: dpy}
}

func (x *XTestClient) Move(px, py int) {
	C.XTestFakeMotionEvent(x.dpy, -1, C.int(px), C.int(py), 0)
}

func (x *XTestClient) Button(btn uint, down bool) {
	var isPress C.int
	if down {
		isPress = 1
	}
	C.XTestFakeButtonEvent(x.dpy, C.uint(btn), isPress, 0)
}

func (x *XTestClient) Flush() {
	C.XFlush(x.dpy)
}

func (x *XTestClient) Close() {
	if x.dpy != nil {
		C.XCloseDisplay(x.dpy)
		x.dpy = nil
	}
}
