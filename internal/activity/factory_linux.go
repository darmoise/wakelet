//go:build linux

package activity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
)

const backendHints = `no input backend available (tried uinput and xdotool). Hints:
  - load the module:      sudo modprobe uinput
  - allow access:         udev rule  KERNEL=="uinput", GROUP="input", MODE="0660"
                          and add your user to the "input" group (re-login required)
  - or install xdotool (X11 only; does not work under Wayland)`

func newActor(mode Mode, key Key, opts Options) (Actor, error) {
	if mode == ModeInhibit {
		return newSystemdInhibit()
	}
	var in Actor
	var err error
	switch opts.Backend {
	case "auto":
		var uerr error
		in, uerr = newUinput(mode, key)
		if uerr == nil {
			opts.Logger.Info("backend selected", "backend", "uinput")
			break
		}
		opts.Logger.Debug("uinput unavailable", "err", uerr)
		var xerr error
		in, xerr = newXdotool(mode, key)
		if xerr == nil {
			opts.Logger.Info("backend selected", "backend", "xdotool")
			break
		}
		err = fmt.Errorf("%s\n  uinput: %v\n  xdotool: %v", backendHints, uerr, xerr)
	case "uinput":
		if in, err = newUinput(mode, key); err == nil {
			opts.Logger.Info("backend selected", "backend", "uinput")
		} else {
			err = fmt.Errorf("%s\n  uinput: %w", backendHints, err)
		}
	case "xdotool":
		if in, err = newXdotool(mode, key); err == nil {
			opts.Logger.Info("backend selected", "backend", "xdotool")
		} else {
			err = fmt.Errorf("%s\n  xdotool: %w", backendHints, err)
		}
	default:
		err = fmt.Errorf("unknown backend %q (want auto, uinput or xdotool)", opts.Backend)
	}
	if err != nil {
		return nil, err
	}
	if mode != ModeBoth {
		return in, nil
	}
	inh, ierr := newSystemdInhibit()
	if ierr != nil {
		opts.Logger.Warn("sleep inhibition unavailable, continuing with input only", "err", ierr)
		return in, nil
	}
	return &multi{name: in.Name() + "+inhibit", parts: []Actor{in, &optionalActor{Actor: inh, log: opts.Logger}}}, nil
}

// optionalActor never fails Poke: if the wrapped actor breaks, it logs one
// warning and is skipped afterwards.
type optionalActor struct {
	Actor
	log      *slog.Logger
	disabled bool
}

func (o *optionalActor) Poke(ctx context.Context) error {
	if o.disabled {
		return nil
	}
	if err := o.Actor.Poke(ctx); err != nil {
		o.disabled = true
		if o.log != nil {
			o.log.Warn("optional component stopped, continuing without it", "actor", o.Name(), "err", err)
		}
	}
	return nil
}

func pathOf(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New(strings.TrimSpace(name + " not found in PATH"))
	}
	return p, nil
}
