package monitor

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// harness runs Run synchronously with a fake clock. Sleep advances the clock
// by the requested duration and stops the run after `ticks` sleeps.
type harness struct {
	now      time.Time
	ticks    int
	sleeps   int
	cancel   context.CancelFunc
	onTick   func(tick int) // called at the start of every Check
	log      bytes.Buffer
	checks   []time.Time
	attempts []attempt
}

type attempt struct {
	at   time.Time
	text string
	err  error
}

type scriptChecker struct {
	h     *harness
	steps []checkStep
	calls int
}

type checkStep struct {
	p   Presence
	err error
}

func (c *scriptChecker) Check(ctx context.Context) (Presence, error) {
	c.h.checks = append(c.h.checks, c.h.now)
	i := c.calls
	c.calls++
	if i >= len(c.steps) {
		return Active, nil
	}
	s := c.steps[i]
	return s.p, s.err
}

type fakeNotifier struct {
	h      *harness
	fail   func(call int, text string) error
	cost   time.Duration // fake time spent in every call
	calls  int
	sent   []string
	failed int
}

func (n *fakeNotifier) Notify(ctx context.Context, text string) error {
	call := n.calls
	n.calls++
	n.h.now = n.h.now.Add(n.cost)
	var err error
	if n.fail != nil {
		err = n.fail(call, text)
	}
	n.h.attempts = append(n.h.attempts, attempt{n.h.now, text, err})
	if err != nil {
		n.failed++
		return err
	}
	n.sent = append(n.sent, text)
	return nil
}

func newHarness(ticks int) *harness {
	return &harness{now: time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC), ticks: ticks}
}

func (h *harness) run(cfg Config, c Checker, n Notifier) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.cancel = cancel
	cfg.Now = func() time.Time { return h.now }
	cfg.Sleep = func(ctx context.Context, d time.Duration) error {
		h.now = h.now.Add(d)
		h.sleeps++
		if h.sleeps >= h.ticks {
			cancel()
		}
		return ctx.Err()
	}
	if cfg.Hostname == "" {
		cfg.Hostname = "testhost"
	}
	log := slog.New(slog.NewTextHandler(&h.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return Run(ctx, cfg, c, n, log)
}

func baseCfg(threshold int) Config {
	return Config{Interval: 60 * time.Second, Timeout: 10 * time.Second, FailThreshold: threshold}
}

func steps(ps ...Presence) []checkStep {
	var out []checkStep
	for _, p := range ps {
		out = append(out, checkStep{p: p})
	}
	return out
}

func transient(code string, retry time.Duration) checkStep {
	return checkStep{err: &CheckError{Code: code, RetryAfter: retry}}
}

func permanent(code string) checkStep {
	return checkStep{err: &CheckError{Code: code, Permanent: true}}
}

func TestRunAwayThenActive(t *testing.T) {
	h := newHarness(8)
	c := &scriptChecker{h: h, steps: steps(Active, Away, Away, Away, Away, Active, Active, Active)}
	n := &fakeNotifier{h: h}
	if err := h.run(baseCfg(3), c, n); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 2 {
		t.Fatalf("sent %q", n.sent)
	}
	if want := "Your Slack status is AWAY (detected at 2026-12-02T14:03:00Z, host: testhost)."; n.sent[0] != want {
		t.Errorf("away text:\n got %q\nwant %q", n.sent[0], want)
	}
	if want := "Your Slack status is back to ACTIVE at 2026-12-02T14:06:00Z (host: testhost). Was away for 5m0s."; n.sent[1] != want {
		t.Errorf("active text:\n got %q\nwant %q", n.sent[1], want)
	}
}

func TestRunStartMessage(t *testing.T) {
	h := newHarness(1)
	cfg := baseCfg(3)
	cfg.AnnounceStart = true
	n := &fakeNotifier{h: h}
	if err := h.run(cfg, &scriptChecker{h: h, steps: steps(Active)}, n); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 1 || n.sent[0] != "wakelet: Slack presence monitoring started on testhost." {
		t.Fatalf("sent %q", n.sent)
	}
}

func TestRunApproxText(t *testing.T) {
	ev := Event{Kind: EventActive, At: t0, Since: t0.Add(-270 * time.Second), Downtime: 270 * time.Second, Approx: true}
	want := "Your Slack status is back to ACTIVE at 2026-12-02T14:00:00Z (host: h). Was away for about 4m30s (this machine was probably suspended in between)."
	if got := eventText(ev, "h"); got != want {
		t.Errorf("got %q", got)
	}
}

func TestRunTransientErrors(t *testing.T) {
	h := newHarness(8)
	st := []checkStep{{p: Active}, transient("request_failed", 0), transient("invalid_response", 0), transient("http_500", 0),
		transient("ratelimited", 0), transient("invalid_json", 0), transient("x", 0), transient("y", 0)}
	n := &fakeNotifier{h: h}
	if err := h.run(baseCfg(1), &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatal(err)
	}
	if n.calls != 0 {
		t.Fatalf("transient errors must not notify: %q", n.sent)
	}
	if !strings.Contains(h.log.String(), "level=WARN") {
		t.Error("expected warnings")
	}
}

func TestRunTransientErrorsDoNotCountAsAway(t *testing.T) {
	h := newHarness(6)
	st := []checkStep{{p: Away}, transient("e", 0), {p: Away}, transient("e", 0), {p: Away}}
	n := &fakeNotifier{h: h}
	if err := h.run(baseCfg(3), &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatal(err)
	}
	// Three away readings in total, errors in between do not reset the series.
	if len(n.sent) != 1 || !strings.Contains(n.sent[0], "AWAY") {
		t.Fatalf("sent %q", n.sent)
	}
}

func TestRunPermanentFirstCheckIsFatal(t *testing.T) {
	h := newHarness(5)
	n := &fakeNotifier{h: h}
	err := h.run(baseCfg(1), &scriptChecker{h: h, steps: []checkStep{permanent("invalid_auth")}}, n)
	if err == nil || err.Error() != "slack: invalid_auth (check WAKELET_SLACK_TOKEN and WAKELET_SLACK_USER_ID)" {
		t.Fatalf("err = %v", err)
	}
	// Transient errors first, then a permanent one: still fatal.
	h = newHarness(5)
	err = h.run(baseCfg(1), &scriptChecker{h: h, steps: []checkStep{transient("http_500", 0), transient("request_failed", 0), permanent("missing_scope")}}, &fakeNotifier{h: h})
	if err == nil || !strings.Contains(err.Error(), "missing_scope") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunPermanentAfterSuccess(t *testing.T) {
	h := newHarness(7)
	st := []checkStep{{p: Active}, permanent("token_expired"), permanent("token_expired"), transient("http_500", 0),
		permanent("token_expired"), {p: Active}, permanent("invalid_auth")}
	n := &fakeNotifier{h: h}
	if err := h.run(baseCfg(1), &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatalf("must not be fatal after a success: %v", err)
	}
	want := []string{
		"Cannot check Slack presence: token_expired. Check your Slack token and user id.",
		"Cannot check Slack presence: invalid_auth. Check your Slack token and user id.",
	}
	if len(n.sent) != 2 || n.sent[0] != want[0] || !strings.HasPrefix(n.sent[1], want[1]) {
		t.Fatalf("sent %q", n.sent)
	}
}

func TestRunSlackRetryAfter(t *testing.T) {
	h := newHarness(6)
	st := []checkStep{{p: Active}, transient("ratelimited", 150*time.Second), {p: Active}, {p: Active}, {p: Active}, {p: Active}}
	n := &fakeNotifier{h: h}
	if err := h.run(baseCfg(1), &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatal(err)
	}
	// Ticks at 0,60 (error, wait until 210), 120 and 180 skipped, 240 and 300 checked.
	var offs []time.Duration
	for _, c := range h.checks {
		offs = append(offs, c.Sub(h.checks[0]))
	}
	want := []time.Duration{0, 60 * time.Second, 240 * time.Second, 300 * time.Second}
	if len(offs) != len(want) {
		t.Fatalf("checks at %v, want %v", offs, want)
	}
	for i := range want {
		if offs[i] != want[i] {
			t.Fatalf("checks at %v, want %v", offs, want)
		}
	}
}

func TestRunTelegramRetryAfter(t *testing.T) {
	h := newHarness(5)
	n := &fakeNotifier{h: h, fail: func(call int, text string) error {
		if call == 0 {
			return &SendError{Msg: "telegram: Too Many Requests (HTTP 429)", RetryAfter: 150 * time.Second}
		}
		return nil
	}}
	if err := h.run(baseCfg(1), &scriptChecker{h: h, steps: steps(Away, Away, Away, Away, Away)}, n); err != nil {
		t.Fatal(err)
	}
	if len(h.attempts) != 2 {
		t.Fatalf("attempts: %+v", h.attempts)
	}
	start := h.checks[0]
	if h.attempts[0].at != start || h.attempts[1].at.Sub(start) != 180*time.Second {
		t.Errorf("attempt times: %v and %v", h.attempts[0].at.Sub(start), h.attempts[1].at.Sub(start))
	}
	if !strings.HasSuffix(h.attempts[1].text, " (delivered late, event time above)") {
		t.Errorf("late delivery lacks the suffix: %q", h.attempts[1].text)
	}
	if strings.Contains(h.attempts[0].text, "delivered late") {
		t.Errorf("first attempt must not have the suffix")
	}
}

func TestRunSlowNotifierNoFalseGap(t *testing.T) {
	// Every send takes 100s of fake time (more than the interval). Tick starts
	// are 100s apart, below 3*60s+10s, so the away series must survive.
	h := newHarness(3)
	cfg := baseCfg(3)
	cfg.AnnounceStart = true
	n := &fakeNotifier{h: h, cost: 100 * time.Second}
	if err := h.run(cfg, &scriptChecker{h: h, steps: steps(Away, Away, Away)}, n); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 2 || !strings.Contains(n.sent[1], "AWAY") {
		t.Fatalf("sent %q", n.sent)
	}
}

func TestRunFailingNotifierNoFalseGap(t *testing.T) {
	h := newHarness(3)
	cfg := baseCfg(3)
	cfg.AnnounceStart = true
	n := &fakeNotifier{h: h, cost: 100 * time.Second, fail: func(call int, text string) error {
		if call < 2 {
			return errors.New("telegram: boom")
		}
		return nil
	}}
	if err := h.run(cfg, &scriptChecker{h: h, steps: steps(Away, Away, Away)}, n); err != nil {
		t.Fatal(err)
	}
	// The away event is detected on the third tick although earlier sends failed.
	var all []string
	for _, a := range h.attempts {
		all = append(all, a.text)
	}
	if !strings.Contains(strings.Join(all, "|"), "AWAY") {
		t.Fatalf("attempts %q", all)
	}
}

func TestRunQueueStopsAtFirstFailure(t *testing.T) {
	h := newHarness(4)
	cfg := baseCfg(1)
	cfg.AnnounceStart = true
	// Calls: 0 start (fails), 1 start (fails), 2 start ok, 3 away (fails),
	// then on the next tick 4 away ok, 5 active ok.
	n := &fakeNotifier{h: h, fail: func(call int, text string) error {
		if call == 0 || call == 1 || call == 3 {
			return errors.New("telegram: boom")
		}
		return nil
	}}
	// tick0 away -> event Away; tick1 active; tick2 active -> event Active.
	st := steps(Away, Active, Active, Active)
	if err := h.run(cfg, &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, a := range h.attempts {
		kind := "start"
		if strings.Contains(a.text, "AWAY") {
			kind = "away"
		} else if strings.Contains(a.text, "ACTIVE") {
			kind = "active"
		}
		status := "ok"
		if a.err != nil {
			status = "fail"
		}
		order = append(order, kind+":"+status)
	}
	// Tick 0 queues [start, away]: start fails, away is not tried.
	// Tick 1: start fails again. Tick 2 queues active too: start ok, away fails,
	// active is NOT tried. Tick 3: away ok, active ok.
	want := "start:fail start:fail start:ok away:fail away:ok active:ok"
	if got := strings.Join(order, " "); got != want {
		t.Fatalf("order:\n got %s\nwant %s", got, want)
	}
}

func TestRunQueueOverflow(t *testing.T) {
	h := newHarness(21)
	cfg := baseCfg(1)
	var st []checkStep
	for i := 0; i < 7; i++ { // each cycle: away, active, active => two events
		st = append(st, steps(Away, Active, Active)...)
	}
	n := &fakeNotifier{h: h}
	n.fail = func(call int, text string) error {
		if h.sleeps < 20 {
			return errors.New("telegram: down")
		}
		return nil
	}
	if err := h.run(cfg, &scriptChecker{h: h, steps: st}, n); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.log.String(), "queue full") {
		t.Error("expected a queue overflow warning")
	}
	if len(n.sent) != maxQueue {
		t.Fatalf("delivered %d, want %d", len(n.sent), maxQueue)
	}
	// 14 events: the last 10 are kept, i.e. events 5..14 (away/active alternate).
	if !strings.Contains(n.sent[0], "AWAY") || !strings.Contains(n.sent[len(n.sent)-1], "ACTIVE") {
		t.Errorf("unexpected order: %q", n.sent)
	}
}

type blockingNotifier struct{ entered chan struct{} }

func (b blockingNotifier) Notify(ctx context.Context, text string) error {
	close(b.entered)
	<-ctx.Done()
	return ctx.Err()
}

func TestRunCancelDuringSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logb bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logb, nil))
	cfg := baseCfg(1)
	cfg.AnnounceStart = true
	n := blockingNotifier{entered: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, &SlackChecker{BaseURL: "http://127.0.0.1:1", Token: "xoxp-TEST-TOKEN", UserID: "U1"}, n, log)
	}()
	<-n.entered
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
	out := logb.String()
	if !strings.Contains(out, "1 undelivered telegram message(s) dropped") {
		t.Errorf("log lacks the dropped warning: %q", out)
	}
	if strings.Contains(out, "monitoring started") || strings.Contains(out, "xoxp") {
		t.Errorf("log leaks message text or token: %q", out)
	}
}

func TestConfigValidate(t *testing.T) {
	bad := []Config{
		{Interval: 5 * time.Second, Timeout: time.Second, FailThreshold: 1},
		{Interval: time.Minute, Timeout: 500 * time.Millisecond, FailThreshold: 1},
		{Interval: time.Minute, Timeout: time.Minute, FailThreshold: 1},
		{Interval: time.Minute, Timeout: 10 * time.Second, FailThreshold: 0},
	}
	for i, c := range bad {
		if c.Validate() == nil {
			t.Errorf("case %d: want error", i)
		}
	}
	if err := (Config{Interval: 10 * time.Second, Timeout: time.Second, FailThreshold: 1}).Validate(); err != nil {
		t.Error(err)
	}
}
