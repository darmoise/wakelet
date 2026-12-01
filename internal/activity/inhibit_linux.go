//go:build linux

package activity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// inhibitStartupWait is how long a fresh systemd-inhibit must stay alive
// to be considered working (it exits at once if polkit/logind deny it).
const inhibitStartupWait = 400 * time.Millisecond

// inhibitActor holds a systemd-inhibit lock by running
// `systemd-inhibit ... sleep infinity` until Close.
type inhibitActor struct {
	stop   chan struct{}
	done   chan struct{} // closed when the owner goroutine finished
	exited chan struct{} // closed when the child process exited
	once   sync.Once
}

func newSystemdInhibit() (Actor, error) {
	path, err := pathOf("systemd-inhibit")
	if err != nil {
		return nil, err
	}
	return startInhibit(path, "--what=idle:sleep", "--who=wakelet",
		"--why=keep awake", "--mode=block", "sleep", "infinity")
}

// startInhibit runs path with args and returns an error if the process
// exits within inhibitStartupWait.
func startInhibit(path string, args ...string) (*inhibitActor, error) {
	a := &inhibitActor{stop: make(chan struct{}), done: make(chan struct{}), exited: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		// Pdeathsig is tied to the creating thread, so keep it locked until Close.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(a.done)
		var stderr bytes.Buffer
		cmd := exec.Command(path, args...)
		cmd.Stderr = &stderr
		// Own process group so that the whole tree (incl. `sleep`) can be killed.
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM, Setpgid: true}
		if err := cmd.Start(); err != nil {
			ready <- fmt.Errorf("start systemd-inhibit: %w", err)
			return
		}
		go func() {
			cmd.Wait()
			close(a.exited)
		}()
		select {
		case <-a.exited:
			ready <- fmt.Errorf("systemd-inhibit exited immediately: %s", strings.TrimSpace(stderr.String()))
			return
		case <-time.After(inhibitStartupWait):
			ready <- nil
		}
		select {
		case <-a.stop:
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			cmd.Process.Kill()
			<-a.exited
		case <-a.exited:
			<-a.stop
		}
	}()
	if err := <-ready; err != nil {
		<-a.done
		return nil, err
	}
	return a, nil
}

func (a *inhibitActor) Name() string { return "systemd-inhibit" }

// Poke only checks that the lock holder is still alive.
func (a *inhibitActor) Poke(ctx context.Context) error {
	select {
	case <-a.exited:
		return errors.New("systemd-inhibit process exited")
	default:
		return nil
	}
}

func (a *inhibitActor) Close() error {
	a.once.Do(func() { close(a.stop) })
	<-a.done
	return nil
}
