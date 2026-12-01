// Package activity simulates user activity and/or inhibits OS sleep.
package activity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Actor performs one activity action per Poke.
type Actor interface {
	Name() string
	Poke(ctx context.Context) error
	// Close releases resources; it is idempotent.
	Close() error
}

// Mode selects what the actor does.
type Mode string

const (
	ModeMouse   Mode = "mouse"
	ModeKey     Mode = "key"
	ModeBoth    Mode = "both"
	ModeInhibit Mode = "inhibit"
)

// ParseMode validates a mode name.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(strings.ToLower(s)); m {
	case ModeMouse, ModeKey, ModeBoth, ModeInhibit:
		return m, nil
	}
	return "", fmt.Errorf("unknown mode %q (want mouse, key, both or inhibit)", s)
}

// Options configures New.
type Options struct {
	Key     string // key name for key/both modes, default "f15"
	Backend string // Linux only: auto, uinput, xdotool
	Logger  *slog.Logger
}

// ErrUnsupported is returned when the OS has no implementation.
var ErrUnsupported = errors.New("unsupported operating system")

// DefaultKey is the key used when none is given.
const DefaultKey = "f15"

// New creates an Actor for the current OS.
func New(mode Mode, opts Options) (Actor, error) {
	if _, err := ParseMode(string(mode)); err != nil {
		return nil, err
	}
	if opts.Key == "" {
		opts.Key = DefaultKey
	}
	if opts.Backend == "" {
		opts.Backend = "auto"
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	key, err := ParseKey(opts.Key)
	if err != nil {
		return nil, err
	}
	return newActor(mode, key, opts)
}

// Key describes a key for all backends.
type Key struct {
	Name   string
	VK     uint16 // Windows virtual-key code
	Code   uint16 // Linux KEY_* code
	Keysym string // X keysym (xdotool)
}

var keys = map[string]Key{
	"scrolllock": {Name: "scrolllock", VK: 0x91, Code: 70, Keysym: "Scroll_Lock"},
	"shift":      {Name: "shift", VK: 0x10, Code: 42, Keysym: "Shift_L"},
}

func init() {
	for i := 0; i < 12; i++ {
		n := 13 + i
		name := fmt.Sprintf("f%d", n)
		keys[name] = Key{Name: name, VK: uint16(0x7C + i), Code: uint16(183 + i), Keysym: fmt.Sprintf("F%d", n)}
	}
}

// ParseKey resolves a key name (case-insensitive).
func ParseKey(name string) (Key, error) {
	if k, ok := keys[strings.ToLower(strings.TrimSpace(name))]; ok {
		return k, nil
	}
	return Key{}, fmt.Errorf("unknown key %q (want f13..f24, scrolllock or shift)", name)
}

// sleepCtx waits for d or until ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// multi combines several actors.
type multi struct {
	name  string
	parts []Actor
}

func (m *multi) Name() string { return m.name }

func (m *multi) Poke(ctx context.Context) error {
	var errs []error
	for _, p := range m.parts {
		if err := p.Poke(ctx); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
		}
	}
	return errors.Join(errs...)
}

func (m *multi) Close() error {
	var errs []error
	for _, p := range m.parts {
		if err := p.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
