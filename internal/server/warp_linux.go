//go:build linux

package server

import (
	"log"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

const (
	evAbs         = 0x03
	absX          = 0x00
	absY          = 0x01
	btnLeftCode   = 272
	uiSetEvBit    = 0x40045564
	uiSetKeyBit   = 0x40045565
	uiSetAbsBit   = 0x40045567
	uiAbsSetup    = 0x401c5504
	uiDevSetup    = 0x405c5503
	uiDevCreate   = 0x5501
	uiDevDestroy  = 0x5502
	absMaxCoord   = 65535
)

type uinputAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type uinputAbsSetup struct {
	Code    uint16
	_       uint16
	AbsInfo uinputAbsInfo
}

type uinputID struct {
	Bustype uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputDevSetup struct {
	ID           uinputID
	Name         [80]byte
	FFEffectsMax uint32
}

// localCursorWarper uses a virtual /dev/uinput absolute pointer so LanKVM can warp
// the real Wayland/X11 cursor on Pop!_OS to exact (x, y) edge-crossing coordinates.
type localCursorWarper struct {
	mu   sync.Mutex
	file *os.File
}

func newLocalWarper() *localCursorWarper {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		log.Printf("[layout] /dev/uinput unavailable for local cursor warp (%v); edge warp disabled on local", err)
		return nil
	}
	fd := f.Fd()
	ioctl := func(req, val uintptr) error {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, val)
		if errno != 0 {
			return errno
		}
		return nil
	}

	_ = ioctl(uiSetEvBit, evSyn)
	_ = ioctl(uiSetEvBit, evKey)
	_ = ioctl(uiSetEvBit, evAbs)
	_ = ioctl(uiSetKeyBit, btnLeftCode)
	_ = ioctl(uiSetAbsBit, absX)
	_ = ioctl(uiSetAbsBit, absY)

	setupAbs := func(code uint16) error {
		as := uinputAbsSetup{
			Code: code,
			AbsInfo: uinputAbsInfo{
				Minimum: 0,
				Maximum: absMaxCoord,
			},
		}
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uiAbsSetup, uintptr(unsafe.Pointer(&as)))
		if errno != 0 {
			return errno
		}
		return nil
	}
	if err := setupAbs(absX); err != nil {
		log.Printf("[layout] uinput ABS_X setup failed: %v", err)
		_ = f.Close()
		return nil
	}
	if err := setupAbs(absY); err != nil {
		log.Printf("[layout] uinput ABS_Y setup failed: %v", err)
		_ = f.Close()
		return nil
	}

	var setup uinputDevSetup
	setup.ID.Bustype = 0x03 // BUS_USB
	setup.ID.Vendor = 0x1d6b
	setup.ID.Product = 0x0105
	setup.ID.Version = 1
	copy(setup.Name[:], "OwlKVM Virtual Cursor Warp")

	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uiDevSetup, uintptr(unsafe.Pointer(&setup)))
	if errno != 0 {
		log.Printf("[layout] uinput UI_DEV_SETUP failed: %v", errno)
		_ = f.Close()
		return nil
	}
	if err := ioctl(uiDevCreate, 0); err != nil {
		log.Printf("[layout] uinput UI_DEV_CREATE failed: %v", err)
		_ = f.Close()
		return nil
	}

	log.Printf("[layout] created /dev/uinput absolute pointer for seamless local cursor warping")
	return &localCursorWarper{file: f}
}

func (w *localCursorWarper) WarpTo(x, y float64, maxW, maxH int) {
	if w == nil || w.file == nil || maxW <= 0 || maxH <= 0 {
		return
	}
	ax := int32((x / float64(maxW)) * float64(absMaxCoord))
	ay := int32((y / float64(maxH)) * float64(absMaxCoord))
	if ax < 0 {
		ax = 0
	} else if ax > absMaxCoord {
		ax = absMaxCoord
	}
	if ay < 0 {
		ay = 0
	} else if ay > absMaxCoord {
		ay = absMaxCoord
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.emit(evAbs, absX, ax)
	w.emit(evAbs, absY, ay)
	w.emit(evSyn, 0, 0)
}

func (w *localCursorWarper) emit(typ, code uint16, val int32) {
	ev := rawInputEvent{Type: typ, Code: code, Value: val}
	buf := (*[eventBytes]byte)(unsafe.Pointer(&ev))[:]
	_, _ = w.file.Write(buf)
}

func (w *localCursorWarper) Close() {
	if w == nil || w.file == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, w.file.Fd(), uiDevDestroy, 0)
	_ = w.file.Close()
	w.file = nil
}
