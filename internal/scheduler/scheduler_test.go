package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func testLog() (*slog.Logger, *bytes.Buffer) {
	var b bytes.Buffer
	return slog.New(slog.NewTextHandler(&b, nil)), &b
}

// fakeSleep returns immediately unless ctx is done.
func fakeSleep(ctx context.Context, d time.Duration) error { return ctx.Err() }

type fakePoker struct {
	calls  int
	errs   []bool // errs[i] == true: i-th call fails
	cancel func()
	stopAt int // cancel after this many calls
}

func (f *fakePoker) Name() string { return "fake" }
func (f *fakePoker) Poke(ctx context.Context) error {
	i := f.calls
	f.calls++
	if f.cancel != nil && f.calls >= f.stopAt {
		f.cancel()
	}
	if i < len(f.errs) && f.errs[i] {
		return errors.New("boom")
	}
	return nil
}

func baseCfg() Config {
	return Config{Interval: 10 * time.Second, Jitter: time.Second, Immediate: true, Sleep: fakeSleep, Rand: func() float64 { return 0.5 }}
}

func TestNextDelay(t *testing.T) {
	if d := NextDelay(10*time.Second, 2*time.Second, 0); d != 8*time.Second {
		t.Errorf("rnd=0: %v", d)
	}
	d := NextDelay(10*time.Second, 2*time.Second, 0.999999999)
	if d < 12*time.Second-time.Millisecond || d > 12*time.Second {
		t.Errorf("rnd~1: %v", d)
	}
	if d := NextDelay(10*time.Second, 0, 0.7); d != 10*time.Second {
		t.Errorf("jitter=0: %v", d)
	}
}

func TestValidate(t *testing.T) {
	s := time.Second
	tests := []struct {
		name string
		c    Config
		ok   bool
	}{
		{"ok", Config{Interval: 30 * s, Jitter: 5 * s}, true},
		{"interval 0", Config{}, false},
		{"interval <1s", Config{Interval: 500 * time.Millisecond}, false},
		{"neg jitter", Config{Interval: 5 * s, Jitter: -s}, false},
		{"jitter > interval", Config{Interval: 5 * s, Jitter: 10 * s}, false},
		{"interval-jitter <1s", Config{Interval: 5 * s, Jitter: 4500 * time.Millisecond}, false},
		{"interval-jitter =1s", Config{Interval: 5 * s, Jitter: 4 * s}, true},
		{"neg max errors", Config{Interval: 5 * s, MaxErrors: -1}, false},
		{"neg duration", Config{Interval: 5 * s, Duration: -s}, false},
	}
	for _, tt := range tests {
		if err := tt.c.Validate(); (err == nil) != tt.ok {
			t.Errorf("%s: err=%v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

func TestRunCallsAndImmediate(t *testing.T) {
	for _, imm := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		p := &fakePoker{cancel: cancel, stopAt: 3}
		cfg := baseCfg()
		cfg.Immediate = imm
		sleeps := 0
		cfg.Sleep = func(ctx context.Context, d time.Duration) error { sleeps++; return ctx.Err() }
		log, _ := testLog()
		if err := Run(ctx, cfg, p, log); err != nil {
			t.Fatal(err)
		}
		if p.calls != 3 {
			t.Errorf("imm=%v calls=%d", imm, p.calls)
		}
		// the last sleep is the one aborted by the cancelled context
		want := 3
		if !imm {
			want = 4
		}
		if sleeps != want {
			t.Errorf("imm=%v sleeps=%d want %d", imm, sleeps, want)
		}
		cancel()
	}
}

func TestRunMaxErrors(t *testing.T) {
	p := &fakePoker{errs: []bool{true, true, true, true}}
	cfg := baseCfg()
	cfg.MaxErrors = 3
	log, _ := testLog()
	if err := Run(context.Background(), cfg, p, log); err == nil {
		t.Fatal("expected error")
	}
	if p.calls != 3 {
		t.Errorf("calls=%d", p.calls)
	}
}

func TestRunMaxErrorsReset(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &fakePoker{errs: []bool{true, true, false, true, true, false, true}, cancel: cancel, stopAt: 7}
	cfg := baseCfg()
	cfg.MaxErrors = 3
	log, _ := testLog()
	if err := Run(ctx, cfg, p, log); err != nil {
		t.Fatal(err)
	}
	if p.calls != 7 {
		t.Errorf("calls=%d", p.calls)
	}
}

func TestRunUnlimitedErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make([]bool, 20)
	for i := range errs {
		errs[i] = true
	}
	p := &fakePoker{errs: errs, cancel: cancel, stopAt: 20}
	cfg := baseCfg()
	log, _ := testLog()
	if err := Run(ctx, cfg, p, log); err != nil {
		t.Fatal(err)
	}
}

func TestRunCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	cfg := Config{Interval: time.Hour, Jitter: time.Minute} // real Sleep
	log, _ := testLog()
	start := time.Now()
	if err := Run(ctx, cfg, &fakePoker{}, log); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Error("did not stop quickly")
	}
}

func TestRunDuration(t *testing.T) {
	cfg := baseCfg()
	cfg.Immediate = false
	cfg.Duration = time.Millisecond
	cfg.Sleep = func(ctx context.Context, d time.Duration) error { <-ctx.Done(); return ctx.Err() }
	log, buf := testLog()
	if err := Run(context.Background(), cfg, &fakePoker{}, log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "duration elapsed") {
		t.Errorf("log: %q", buf.String())
	}
}

func TestRunParentCancelNoDurationLog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := baseCfg()
	cfg.Duration = time.Hour
	log, buf := testLog()
	if err := Run(ctx, cfg, &fakePoker{}, log); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "duration elapsed") {
		t.Errorf("unexpected log: %q", buf.String())
	}
}
