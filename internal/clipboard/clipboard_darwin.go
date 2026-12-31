//go:build darwin

package clipboard

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Foundation
#include "pasteboard_darwin.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"unsafe"
)

const (
	KindEmpty = 0
	KindText  = 1
	KindPNG   = 2
)

type DarwinClipboard struct{}

// ReadItem reads either a PNG image (KindPNG) or UTF-8 text (KindText) from NSPasteboard.
func (c *DarwinClipboard) ReadItem() (int, []byte, error) {
	var ptr *C.uint8_t
	var length C.size_t
	kind := int(C.pb_read(&ptr, &length))
	if kind == KindEmpty || ptr == nil || length == 0 {
		return KindEmpty, nil, nil
	}
	defer C.free(unsafe.Pointer(ptr))
	out := C.GoBytes(unsafe.Pointer(ptr), C.int(length))
	return kind, out, nil
}

func (c *DarwinClipboard) Read() ([]byte, error) {
	kind, data, err := c.ReadItem()
	if err != nil || kind != KindText {
		return nil, err
	}
	return data, nil
}

func (c *DarwinClipboard) Write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	rc := C.pb_write_text((*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
	if rc != 0 {
		return fmt.Errorf("pb_write_text failed (%d)", int(rc))
	}
	return nil
}

func (c *DarwinClipboard) WritePNG(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	rc := C.pb_write_png((*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
	if rc != 0 {
		return fmt.Errorf("pb_write_png failed (%d)", int(rc))
	}
	return nil
}
