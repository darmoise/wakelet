//go:build linux

package activity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// xdotoolActor is the X11 fallback backend.
type xdotoolActor struct {
	path            string
	mouse, keyboard bool
	keysym          string

	mu  sync.Mutex
	dir int
}

func newXdotool(mode Mode, key Key) (Actor, error) {
	path, err := pathOf("xdotool")
	if err != nil {
		return nil, err
	}
	if os.Getenv("DISPLAY") == "" {
		return nil, errors.New("DISPLAY is not set")
	}
	return &xdotoolActor{
		path:     path,
		mouse:    mode == ModeMouse || mode == ModeBoth,
		keyboard: mode == ModeKey || mode == ModeBoth,
		keysym:   key.Keysym,
	}, nil
}

func (x *xdotoolActor) Name() string { return "xdotool" }

func (x *xdotoolActor) run(ctx context.Context, args ...string) error {
	if out, err := exec.CommandContext(ctx, x.path, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("xdotool %v: %w (%s)", args, err, out)
	}
	return nil
}

func (x *xdotoolActor) Poke(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.mouse {
		if x.dir == 0 {
			x.dir = 1
		}
		d := x.dir
		x.dir = -d
		if err := x.run(ctx, "mousemove_relative", "--", fmt.Sprint(d), "0"); err != nil {
			return err
		}
		// Always move back, even if ctx was cancelled in between.
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := x.run(bctx, "mousemove_relative", "--", fmt.Sprint(-d), "0"); err != nil {
			return err
		}
	}
	if x.keyboard {
		return x.run(ctx, "key", x.keysym)
	}
	return nil
}

func (x *xdotoolActor) Close() error { return nil }
