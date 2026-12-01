//go:build windows

package activity

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                      = syscall.NewLazyDLL("user32.dll")
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procSendInput               = user32.NewProc("SendInput")
	procSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseeventfMove = 0x0001
	keyeventfKeyUp  = 0x0002

	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002
	esContinuous      = 0x80000000
)

// mouseInput mirrors MOUSEINPUT.
type mouseInput struct {
	dx, dy      int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// keybdInput mirrors KEYBDINPUT.
type keybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// mouseEvent and keyEvent mirror INPUT (40 bytes on 64-bit Windows) with
// the mouse or keyboard member of the union; the padding fills the union
// up to the size of its largest member (MOUSEINPUT).
type mouseEvent struct {
	typ uint32
	mi  mouseInput
}

type keyEvent struct {
	typ uint32
	ki  keybdInput
	_   [unsafe.Sizeof(mouseInput{}) - unsafe.Sizeof(keybdInput{})]byte
}

func sendInput(first unsafe.Pointer, n int, size uintptr) error {
	r, _, err := procSendInput.Call(uintptr(n), uintptr(first), size)
	if r == 0 {
		return fmt.Errorf("SendInput failed: %w", err)
	}
	if int(r) != n {
		return fmt.Errorf("SendInput injected %d of %d events", r, n)
	}
	return nil
}

func sendMouseMove(dx int32) error {
	ev := mouseEvent{typ: inputMouse, mi: mouseInput{dx: dx, dwFlags: mouseeventfMove}}
	return sendInput(unsafe.Pointer(&ev), 1, unsafe.Sizeof(ev))
}

func sendKeyTap(vk uint16) error {
	evs := [2]keyEvent{
		{typ: inputKeyboard, ki: keybdInput{wVk: vk}},
		{typ: inputKeyboard, ki: keybdInput{wVk: vk, dwFlags: keyeventfKeyUp}},
	}
	return sendInput(unsafe.Pointer(&evs[0]), 2, unsafe.Sizeof(evs[0]))
}

// winInput injects mouse/keyboard input with SendInput.
type winInput struct {
	name     string
	mouse    bool
	keyboard bool
	key      Key

	mu  sync.Mutex
	dir int32 // next direction: +1 or -1 (0 means +1)
}

func (w *winInput) Name() string { return w.name }

func (w *winInput) Poke(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.mouse {
		if w.dir == 0 {
			w.dir = 1
		}
		d := w.dir
		w.dir = -d // alternate direction between calls (cursor at an edge)
		if err := sendMouseMove(d); err != nil {
			return err
		}
		perr := sleepCtx(ctx, 50*time.Millisecond)
		if err := sendMouseMove(-d); err != nil { // always move back
			return err
		}
		if perr != nil {
			return perr
		}
	}
	if w.keyboard {
		return sendKeyTap(w.key.VK)
	}
	return nil
}

func (w *winInput) Close() error { return nil }

// winInhibit keeps the system awake with SetThreadExecutionState. The call
// is thread-bound, so a dedicated locked goroutine owns it until Close.
type winInhibit struct {
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

func newWinInhibit() (Actor, error) {
	a := &winInhibit{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(a.done)
		r, _, err := procSetThreadExecutionState.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired))
		if r == 0 {
			ready <- fmt.Errorf("SetThreadExecutionState failed: %w", err)
			return
		}
		ready <- nil
		<-a.stop
		procSetThreadExecutionState.Call(uintptr(esContinuous))
	}()
	if err := <-ready; err != nil {
		<-a.done
		return nil, err
	}
	return a, nil
}

func (a *winInhibit) Name() string                   { return "windows/inhibit" }
func (a *winInhibit) Poke(ctx context.Context) error { return nil }

func (a *winInhibit) Close() error {
	a.once.Do(func() { close(a.stop) })
	<-a.done
	return nil
}
