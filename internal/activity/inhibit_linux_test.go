//go:build linux

package activity

import (
	"context"
	"strings"
	"testing"
)

func TestInhibitEarlyExit(t *testing.T) {
	a, err := startInhibit("/bin/sh", "-c", "echo denied >&2; exit 1")
	if err == nil {
		a.Close()
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "denied") {
		t.Errorf("stderr not captured: %v", err)
	}
}

func TestInhibitRunsAndCloses(t *testing.T) {
	a, err := startInhibit("/bin/sh", "-c", "sleep 30")
	if err != nil {
		t.Skip(err)
	}
	if err := a.Poke(context.Background()); err != nil {
		t.Error(err)
	}
	a.Close()
	a.Close() // idempotent
	if err := a.Poke(context.Background()); err == nil {
		t.Error("expected error after Close")
	}
}

type failActor struct{ n int }

func (f *failActor) Name() string               { return "f" }
func (f *failActor) Poke(context.Context) error { f.n++; return context.Canceled }
func (f *failActor) Close() error               { return nil }

func TestOptionalActorSwallowsErrors(t *testing.T) {
	f := &failActor{}
	o := &optionalActor{Actor: f, log: nil}
	for i := 0; i < 3; i++ {
		if err := o.Poke(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if f.n != 1 {
		t.Errorf("inner poked %d times, want 1 (disabled after first failure)", f.n)
	}
}
