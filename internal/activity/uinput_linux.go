//go:build linux

package activity

import (
	"context"
	"fmt"
	"io"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Linux input/uinput constants (linux/input-event-codes.h, linux/uinput.h).
const (
	uiDevCreate  = 0x5501     // UI_DEV_CREATE  = _IO('U', 1)
	uiDevDestroy = 0x5502     // UI_DEV_DESTROY = _IO('U', 2)
	uiSetEvbit   = 0x40045564 // UI_SET_EVBIT   = _IOW('U', 100, int)
	uiSetKeybit  = 0x40045565 // UI_SET_KEYBIT  = _IOW('U', 101, int)
	uiSetRelbit  = 0x40045566 // UI_SET_RELBIT  = _IOW('U', 102, int)
	uiDevSetup   = 0x405c5503 // UI_DEV_SETUP  = _IOW('U', 3, struct uinput_setup)

	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02

	relX = 0x00
	relY = 0x01

	synReport  = 0
	btnLeft    = 0x110
	busVirtual = 0x06
)

// inputID mirrors struct input_id.
type inputID struct {
	Bustype, Vendor, Product, Version uint16
}

// uinputSetup mirrors struct uinput_setup (92 bytes).
type uinputSetup struct {
	ID           inputID
	Name         [80]byte
	FFEffectsMax uint32
}

// inputEvent mirrors struct input_event (24 bytes on 64-bit); time is zero.
type inputEvent struct {
	Time  syscall.Timeval
	Type  uint16
	Code  uint16
	Value int32
}

// writeEvent writes one input_event with a single Write call.
func writeEvent(w io.Writer, typ, code uint16, value int32) error {
	ev := inputEvent{Type: typ, Code: code, Value: value}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&ev)), unsafe.Sizeof(ev))
	n, err := w.Write(b)
	if err != nil {
		return err
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	return nil
}

func writeSyn(w io.Writer) error { return writeEvent(w, evSyn, synReport, 0) }

type pauseFunc func(ctx context.Context, d time.Duration) error

// pokeMouse emits a +dx move, a pause, then -dx; each group ends with SYN_REPORT.
func pokeMouse(ctx context.Context, w io.Writer, dx int32, pause pauseFunc) error {
	if err := writeEvent(w, evRel, relX, dx); err != nil {
		return err
	}
	if err := writeSyn(w); err != nil {
		return err
	}
	perr := pause(ctx, 50*time.Millisecond)
	if err := writeEvent(w, evRel, relX, -dx); err != nil { // always move back
		return err
	}
	if err := writeSyn(w); err != nil {
		return err
	}
	return perr
}

// pokeKey emits press, pause, release; each group ends with SYN_REPORT.
func pokeKey(ctx context.Context, w io.Writer, code uint16, pause pauseFunc) error {
	if err := writeEvent(w, evKey, code, 1); err != nil {
		return err
	}
	if err := writeSyn(w); err != nil {
		return err
	}
	perr := pause(ctx, 20*time.Millisecond)
	if err := writeEvent(w, evKey, code, 0); err != nil { // always release
		return err
	}
	if err := writeSyn(w); err != nil {
		return err
	}
	return perr
}

// fdWriter writes to a raw file descriptor, one write(2) per call.
type fdWriter int

func (f fdWriter) Write(b []byte) (int, error) {
	for {
		n, err := syscall.Write(int(f), b)
		if err == syscall.EINTR {
			continue
		}
		return n, err
	}
}

func ioctl(fd int, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg); e != 0 {
		return e
	}
	return nil
}

// ioctlPtr passes a pointer argument; the uintptr conversion must stay
// inside the Syscall call expression (unsafe.Pointer rule).
func ioctlPtr(fd int, req uintptr, p unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(p)); e != 0 {
		return e
	}
	return nil
}

type uinputActor struct {
	mouse, keyboard bool
	code            uint16

	mu     sync.Mutex
	fd     int
	closed bool
	dir    int32
}

func newUinput(mode Mode, key Key) (Actor, error) {
	fd, err := syscall.Open("/dev/uinput", syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/uinput: %w", err)
	}
	fail := func(what string, err error) (Actor, error) {
		syscall.Close(fd)
		return nil, fmt.Errorf("uinput %s: %w", what, err)
	}
	for _, ev := range []uintptr{evKey, evRel, evSyn} {
		if err := ioctl(fd, uiSetEvbit, ev); err != nil {
			return fail("UI_SET_EVBIT", err)
		}
	}
	for _, k := range []uintptr{btnLeft, uintptr(key.Code)} {
		if err := ioctl(fd, uiSetKeybit, k); err != nil {
			return fail("UI_SET_KEYBIT", err)
		}
	}
	for _, r := range []uintptr{relX, relY} {
		if err := ioctl(fd, uiSetRelbit, r); err != nil {
			return fail("UI_SET_RELBIT", err)
		}
	}
	setup := uinputSetup{ID: inputID{Bustype: busVirtual, Vendor: 0x1, Product: 0x1, Version: 1}}
	copy(setup.Name[:79], "wakelet virtual input")
	if err := ioctlPtr(fd, uiDevSetup, unsafe.Pointer(&setup)); err != nil {
		return fail("UI_DEV_SETUP", err)
	}
	if err := ioctl(fd, uiDevCreate, 0); err != nil {
		return fail("UI_DEV_CREATE", err)
	}
	// Let userspace (udev, compositor) notice the new device.
	time.Sleep(150 * time.Millisecond)
	return &uinputActor{
		mouse:    mode == ModeMouse || mode == ModeBoth,
		keyboard: mode == ModeKey || mode == ModeBoth,
		code:     key.Code,
		fd:       fd,
	}, nil
}

func (u *uinputActor) Name() string { return "uinput" }

func (u *uinputActor) Poke(ctx context.Context) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return fmt.Errorf("uinput device closed")
	}
	w := fdWriter(u.fd)
	if u.mouse {
		if u.dir == 0 {
			u.dir = 1
		}
		d := u.dir
		u.dir = -d // alternate direction between calls (cursor at an edge)
		if err := pokeMouse(ctx, w, d, sleepCtx); err != nil {
			return err
		}
	}
	if u.keyboard {
		return pokeKey(ctx, w, u.code, sleepCtx)
	}
	return nil
}

func (u *uinputActor) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	u.closed = true
	derr := ioctl(u.fd, uiDevDestroy, 0)
	cerr := syscall.Close(u.fd)
	if derr != nil {
		return derr
	}
	return cerr
}
