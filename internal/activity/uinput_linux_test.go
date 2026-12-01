//go:build linux

package activity

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"
	"unsafe"
)

func TestStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(inputEvent{}); unsafe.Sizeof(uintptr(0)) == 8 && got != 24 {
		t.Errorf("sizeof(inputEvent) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(uinputSetup{}); got != 92 {
		t.Errorf("sizeof(uinputSetup) = %d, want 92", got)
	}
}

type ev struct {
	typ, code uint16
	val       int32
}

func decode(t *testing.T, b []byte) []ev {
	t.Helper()
	sz := int(unsafe.Sizeof(inputEvent{}))
	tOff := int(unsafe.Offsetof(inputEvent{}.Type))
	if len(b)%sz != 0 {
		t.Fatalf("length %d not a multiple of %d", len(b), sz)
	}
	var out []ev
	for i := 0; i < len(b); i += sz {
		e := b[i : i+sz]
		for _, z := range e[:tOff] {
			if z != 0 {
				t.Fatal("time not zero")
			}
		}
		out = append(out, ev{
			binary.NativeEndian.Uint16(e[tOff:]),
			binary.NativeEndian.Uint16(e[tOff+2:]),
			int32(binary.NativeEndian.Uint32(e[tOff+4:])),
		})
	}
	return out
}

func noPause(context.Context, time.Duration) error { return nil }

func checkEqual(t *testing.T, got, want []ev) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestPokeMouseEvents(t *testing.T) {
	var buf bytes.Buffer
	if err := pokeMouse(context.Background(), &buf, 1, noPause); err != nil {
		t.Fatal(err)
	}
	checkEqual(t, decode(t, buf.Bytes()), []ev{
		{evRel, relX, 1}, {evSyn, synReport, 0},
		{evRel, relX, -1}, {evSyn, synReport, 0},
	})
}

func TestPokeKeyEvents(t *testing.T) {
	var buf bytes.Buffer
	if err := pokeKey(context.Background(), &buf, 185, noPause); err != nil {
		t.Fatal(err)
	}
	checkEqual(t, decode(t, buf.Bytes()), []ev{
		{evKey, 185, 1}, {evSyn, synReport, 0},
		{evKey, 185, 0}, {evSyn, synReport, 0},
	})
}

func TestUinputCloseIdempotent(t *testing.T) {
	u := &uinputActor{closed: true}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
}
