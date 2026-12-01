//go:build windows

package activity

import (
	"testing"
	"unsafe"
)

func TestInputSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(mouseEvent{}); got != 40 {
			t.Errorf("sizeof(INPUT mouse) = %d, want 40", got)
		}
	}
	if unsafe.Sizeof(mouseEvent{}) != unsafe.Sizeof(keyEvent{}) {
		t.Errorf("mouse and key INPUT sizes differ")
	}
}
