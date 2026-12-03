package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wakelet/internal/activity"
	"wakelet/internal/monitor"
)

const (
	testSlackTok = "xoxp-TEST-TOKEN"
	testTgTok    = "123456:TEST-TOKEN"
	testChat     = "-100777888"
)

var allSecrets = []string{testSlackTok, testTgTok, testChat}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeActor is a keep-awake actor that counts calls.
type fakeActor struct {
	mu      sync.Mutex
	pokes   int
	closed  int
	pokeErr error
}

func (a *fakeActor) Name() string { return "fake" }
func (a *fakeActor) Poke(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pokes++
	return a.pokeErr
}
func (a *fakeActor) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed++
	return nil
}
func (a *fakeActor) counts() (int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pokes, a.closed
}

type fakeChecker struct {
	mu     sync.Mutex
	calls  int
	result func() (monitor.Presence, error)
}

func (c *fakeChecker) Check(context.Context) (monitor.Presence, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	if c.result != nil {
		return c.result()
	}
	return monitor.Active, nil
}

type fakeNotifier struct {
	mu   sync.Mutex
	sent []string
}

func (n *fakeNotifier) Notify(_ context.Context, text string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, text)
	return nil
}

// env bundles the fakes behind a deps value.
type env struct {
	vars        map[string]string
	envPath     string
	actor       *fakeActor
	actorCalls  int
	actorErr    error
	checker     *fakeChecker
	notifier    *fakeNotifier
	notifierArg [2]string
	checkerArg  [2]string
	mu          sync.Mutex
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return &env{
		vars: map[string]string{
			envSlackToken: testSlackTok, envSlackUser: "U123ABC",
			envTelegramTok: testTgTok, envTelegramChat: testChat,
		},
		envPath:  filepath.Join(t.TempDir(), "no-such.env"),
		actor:    &fakeActor{},
		checker:  &fakeChecker{},
		notifier: &fakeNotifier{},
	}
}

func (e *env) deps() deps {
	return deps{
		getenv: func(k string) string {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.vars[k]
		},
		defaultEnvPath: e.envPath,
		newChecker: func(token, userID string) monitor.Checker {
			e.mu.Lock()
			e.checkerArg = [2]string{token, userID}
			e.mu.Unlock()
			return e.checker
		},
		newNotifier: func(token, chatID string) monitor.Notifier {
			e.mu.Lock()
			e.notifierArg = [2]string{token, chatID}
			e.mu.Unlock()
			return e.notifier
		},
		newActor: func(activity.Mode, activity.Options) (poker, error) {
			e.mu.Lock()
			e.actorCalls++
			e.mu.Unlock()
			if e.actorErr != nil {
				return nil, e.actorErr
			}
			return e.actor, nil
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
				return nil
			}
		},
	}
}

func (e *env) run(args ...string) (int, string, string) {
	var out, errb syncBuf
	rc := runWith(args, &out, &errb, e.deps())
	return rc, out.String(), errb.String()
}

func (e *env) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.actorCalls
}

func runArgs(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := run(args, &out, &errb)
	return rc, out.String(), errb.String()
}

func assertASCII(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r > 127 {
			t.Fatalf("non-ASCII rune %q in output", r)
		}
	}
}

func assertNoSecrets(t *testing.T, outs ...string) {
	t.Helper()
	for _, o := range outs {
		for _, s := range allSecrets {
			if strings.Contains(o, s) {
				t.Fatalf("output leaks a secret: %q", o)
			}
		}
	}
}

func TestHelp(t *testing.T) {
	rc, out, errs := runArgs("help")
	if rc != 0 || errs != "" {
		t.Fatalf("rc=%d stderr=%q", rc, errs)
	}
	for _, want := range []string{
		"Usage:", "--interval", "--dry-run", "Examples", "https://github.com/darmoise/wakelet",
		"--awake", "--watch-slack", "--slack-interval", "--slack-timeout", "--slack-failures", "--env-file",
		"Modes", "WAKELET_SLACK_TOKEN", "WAKELET_SLACK_USER_ID", "WAKELET_TELEGRAM_TOKEN", "WAKELET_TELEGRAM_CHAT_ID",
		"no mode is", "before the first successful Slack response", "wakelet --awake --dry-run", "wakelet --watch-slack",
		"Migration", "Exit codes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	assertASCII(t, out)
	assertNoSecrets(t, out)

	for _, flagArg := range []string{"--help", "-h"} {
		rc, out2, errs := runArgs(flagArg)
		if rc != 0 || errs != "" || out2 != out {
			t.Errorf("%s: rc=%d stderr=%q same=%v", flagArg, rc, errs, out2 == out)
		}
	}
}

func TestVersion(t *testing.T) {
	for _, a := range []string{"version", "--version"} {
		rc, out, errs := runArgs(a)
		if rc != 0 || out != "wakelet dev\n" || errs != "" {
			t.Errorf("%s: rc=%d out=%q stderr=%q", a, rc, out, errs)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	cases := [][]string{{"foo"}, {"--dry-run", "help"}, {"--dry-run", "version"}, {"--awake", "foo"}}
	for _, c := range cases {
		rc, out, errs := runArgs(c...)
		if rc != 2 || out != "" || !strings.Contains(errs, "unknown command") || !strings.Contains(errs, "wakelet help") {
			t.Errorf("%v: rc=%d out=%q stderr=%q", c, rc, out, errs)
		}
		assertASCII(t, errs)
	}
	rc, out, errs := runArgs("--bogus")
	if rc != 2 || out != "" || !strings.Contains(errs, "wakelet help") {
		t.Errorf("--bogus: rc=%d out=%q stderr=%q", rc, out, errs)
	}
	assertASCII(t, errs)
}

func TestNoModeSelected(t *testing.T) {
	for _, args := range [][]string{{}, {"--dry-run"}, {"--duration", "1s"}, {"--log-level", "debug"}} {
		e := newEnv(t)
		rc, out, errs := e.run(args...)
		want := "wakelet: no mode selected: use --awake and/or --watch-slack (see 'wakelet help')"
		if rc != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%v: rc=%d out=%q stderr=%q", args, rc, out, errs)
		}
		if e.calls() != 0 {
			t.Errorf("%v: actor must not be created", args)
		}
		assertASCII(t, errs)
	}
}

func TestFlagConflicts(t *testing.T) {
	awakeOnly := [][]string{
		{"--interval", "30s"}, {"--jitter", "5s"}, {"--mode", "key"}, {"--key", "f16"},
		{"--immediate=false"}, {"--max-errors", "5"}, {"--backend", "auto"},
	}
	for _, a := range awakeOnly {
		e := newEnv(t)
		rc, _, errs := e.run(append([]string{"--watch-slack", "--dry-run"}, a...)...)
		want := a[0]
		if i := strings.Index(want, "="); i >= 0 {
			want = want[:i]
		}
		if rc != 2 || !strings.Contains(errs, want+" requires --awake") {
			t.Errorf("%v: rc=%d stderr=%q", a, rc, errs)
		}
	}
	slackOnly := [][]string{{"--slack-interval", "60s"}, {"--slack-timeout", "10s"}, {"--slack-failures", "3"}, {"--env-file", "x.env"}}
	for _, a := range slackOnly {
		e := newEnv(t)
		rc, _, errs := e.run(append([]string{"--awake", "--dry-run"}, a...)...)
		if rc != 2 || !strings.Contains(errs, a[0]+" requires --watch-slack") {
			t.Errorf("%v: rc=%d stderr=%q", a, rc, errs)
		}
		if e.calls() != 0 {
			t.Errorf("%v: actor must not be created", a)
		}
	}
	// Without any mode the "no mode" error wins over nothing else, but a
	// lone keep-awake flag is still a conflict.
	e := newEnv(t)
	if rc, _, errs := e.run("--mode", "key"); rc != 2 || !strings.Contains(errs, "--mode requires --awake") && !strings.Contains(errs, "no mode selected") {
		t.Errorf("--mode alone: rc=%d stderr=%q", rc, errs)
	}
}

func TestNegativeDuration(t *testing.T) {
	for _, mode := range [][]string{{"--awake"}, {"--watch-slack"}, {"--awake", "--watch-slack"}} {
		e := newEnv(t)
		rc, _, errs := e.run(append(mode, "--dry-run", "--duration=-1s")...)
		if rc != 2 || !strings.Contains(errs, "duration must be >= 0") {
			t.Errorf("%v: rc=%d stderr=%q", mode, rc, errs)
		}
		if e.calls() != 0 {
			t.Errorf("%v: actor must not be created", mode)
		}
	}
}

func TestInvalidValues(t *testing.T) {
	cases := [][]string{
		{"--awake", "--interval", "500ms"},
		{"--awake", "--mode", "nope"},
		{"--awake", "--backend", "nope"},
		{"--watch-slack", "--slack-interval", "5s"},
		{"--watch-slack", "--slack-timeout", "60s"},
		{"--watch-slack", "--slack-failures", "0"},
	}
	for _, c := range cases {
		e := newEnv(t)
		if rc, _, errs := e.run(c...); rc != 2 || errs == "" {
			t.Errorf("%v: rc=%d stderr=%q", c, rc, errs)
		}
	}
}

func TestAwakeDryRun(t *testing.T) {
	e := newEnv(t)
	rc, out, errs := e.run("--awake", "--dry-run", "--duration", "200ms")
	if rc != 0 || out != "" {
		t.Fatalf("rc=%d out=%q stderr=%q", rc, out, errs)
	}
	for _, want := range []string{"poke (dry-run)", "duration elapsed", "awake=true", "watch_slack=false", "mode=both", "key=f15"} {
		if !strings.Contains(errs, want) {
			t.Errorf("log lacks %q: %s", want, errs)
		}
	}
	if strings.Contains(errs, "slack_interval") {
		t.Errorf("keep-awake-only log must have no slack fields: %s", errs)
	}
	if e.calls() != 0 {
		t.Error("activity must not be created in dry-run")
	}
	if e.checker.calls != 0 {
		t.Error("Slack must not be queried without --watch-slack")
	}
}

func TestAwakeReal(t *testing.T) {
	e := newEnv(t)
	rc, _, errs := e.run("--awake", "--duration", "100ms")
	pokes, closed := e.actor.counts()
	if rc != 0 || e.calls() != 1 || pokes == 0 || closed != 1 {
		t.Fatalf("rc=%d calls=%d pokes=%d closed=%d stderr=%s", rc, e.calls(), pokes, closed, errs)
	}
	e = newEnv(t)
	e.actorErr = activity.ErrUnsupported
	if rc, _, _ := e.run("--awake"); rc != 2 {
		t.Errorf("unsupported OS: rc=%d", rc)
	}
	e = newEnv(t)
	e.actorErr = errors.New("no backend")
	if rc, _, _ := e.run("--awake"); rc != 1 {
		t.Errorf("actor error: rc=%d", rc)
	}
}

func TestWatchSlackOnly(t *testing.T) {
	e := newEnv(t)
	rc, out, errs := e.run("--watch-slack", "--duration", "200ms")
	if rc != 0 || out != "" {
		t.Fatalf("rc=%d out=%q stderr=%s", rc, out, errs)
	}
	if e.calls() != 0 {
		t.Error("newActor must not be called in Slack-only mode")
	}
	for _, want := range []string{"duration elapsed", "awake=false", "watch_slack=true", "slack_interval=1m0s", "slack_failures=3"} {
		if !strings.Contains(errs, want) {
			t.Errorf("log lacks %q: %s", want, errs)
		}
	}
	if strings.Contains(errs, "jitter") || strings.Contains(errs, "mode=") {
		t.Errorf("Slack-only log must have no keep-awake fields: %s", errs)
	}
	if e.checker.calls == 0 {
		t.Error("Slack was not checked")
	}
	if e.checkerArg != [2]string{testSlackTok, "U123ABC"} || e.notifierArg != [2]string{testTgTok, testChat} {
		t.Errorf("wrong credentials passed: %v %v", e.checkerArg, e.notifierArg)
	}
	e.notifier.mu.Lock()
	sent := e.notifier.sent
	e.notifier.mu.Unlock()
	if len(sent) != 1 || !strings.Contains(sent[0], "monitoring started") {
		t.Errorf("sent %q", sent)
	}
	assertNoSecrets(t, out, errs)
	assertASCII(t, errs)
}

func TestWatchSlackDryRun(t *testing.T) {
	e := newEnv(t)
	delete(e.vars, envTelegramTok)
	delete(e.vars, envTelegramChat)
	away := true
	e.checker.result = func() (monitor.Presence, error) {
		if away {
			return monitor.Away, nil
		}
		return monitor.Active, nil
	}
	rc, _, errs := e.run("--watch-slack", "--dry-run", "--slack-failures", "1", "--duration", "200ms")
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	if !strings.Contains(errs, "would send telegram message") || !strings.Contains(errs, "AWAY") {
		t.Errorf("dry-run must log the message: %s", errs)
	}
	if e.notifier.sent != nil || e.notifierArg != ([2]string{}) {
		t.Error("the real notifier must not be used in dry-run")
	}
	if strings.Contains(errs, "monitoring started") {
		t.Error("no start message in dry-run")
	}
}

func TestBothModes(t *testing.T) {
	e := newEnv(t)
	rc, _, errs := e.run("--awake", "--watch-slack", "--dry-run", "--duration", "200ms")
	pokes, _ := e.actor.counts()
	if rc != 0 || e.checker.calls == 0 {
		t.Fatalf("rc=%d checks=%d stderr=%s", rc, e.checker.calls, errs)
	}
	_ = pokes
	for _, want := range []string{"awake=true", "watch_slack=true", "mode=both", "slack_interval", "poke (dry-run)", "duration elapsed"} {
		if !strings.Contains(errs, want) {
			t.Errorf("log lacks %q: %s", want, errs)
		}
	}
}

func TestBothModesRealActor(t *testing.T) {
	e := newEnv(t)
	rc, _, errs := e.run("--awake", "--watch-slack", "--duration", "150ms")
	pokes, closed := e.actor.counts()
	if rc != 0 || pokes == 0 || closed != 1 {
		t.Fatalf("rc=%d pokes=%d closed=%d stderr=%s", rc, pokes, closed, errs)
	}
}

func TestKeepAwakeFatalStopsMonitor(t *testing.T) {
	e := newEnv(t)
	e.actor.pokeErr = errors.New("poke boom")
	done := make(chan struct{})
	var rc int
	var errs string
	go func() {
		rc, _, errs = e.run("--awake", "--watch-slack", "--max-errors", "2")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("process did not stop")
	}
	if rc != 1 || !strings.Contains(errs, "consecutive errors") {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	if _, closed := e.actor.counts(); closed != 1 {
		t.Errorf("actor closed %d times", closed)
	}
}

func TestPermanentSlackErrorStopsKeepAwake(t *testing.T) {
	e := newEnv(t)
	e.checker.result = func() (monitor.Presence, error) {
		return "", &monitor.CheckError{Code: "invalid_auth", Permanent: true}
	}
	done := make(chan struct{})
	var rc int
	var errs string
	go func() {
		rc, _, errs = e.run("--awake", "--watch-slack")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("process did not stop")
	}
	want := "wakelet: slack: invalid_auth (check WAKELET_SLACK_TOKEN and WAKELET_SLACK_USER_ID)"
	if rc != 1 || !strings.Contains(errs, want) {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	assertNoSecrets(t, errs)
	// Also with --dry-run and without --awake.
	for _, args := range [][]string{{"--watch-slack"}, {"--watch-slack", "--dry-run"}} {
		if rc, _, errs := e.run(args...); rc != 1 || !strings.Contains(errs, "invalid_auth") {
			t.Errorf("%v: rc=%d stderr=%s", args, rc, errs)
		}
	}
}

func writeEnv(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "my.env")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnvFile(t *testing.T) {
	e := newEnv(t)
	e.vars = map[string]string{}
	p := writeEnv(t, "# comment\nWAKELET_SLACK_TOKEN="+testSlackTok+"\nWAKELET_SLACK_USER_ID='UFILE1'\n"+
		"export WAKELET_TELEGRAM_TOKEN=\""+testTgTok+"\"\nWAKELET_TELEGRAM_CHAT_ID="+testChat+" # chat\nOTHER=1\n")
	rc, _, errs := e.run("--watch-slack", "--env-file", p, "--duration", "100ms", "--log-level", "debug")
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	if e.checkerArg != [2]string{testSlackTok, "UFILE1"} || e.notifierArg != [2]string{testTgTok, testChat} {
		t.Errorf("values from the file were not used: %v %v", e.checkerArg, e.notifierArg)
	}
	if !strings.Contains(errs, "env file loaded") || !strings.Contains(errs, "OTHER") {
		t.Errorf("log: %s", errs)
	}
	assertNoSecrets(t, errs)
}

func TestEnvFileBroadPermsWarn(t *testing.T) {
	e := newEnv(t)
	p := writeEnv(t, "WAKELET_SLACK_USER_ID=UFILE1\n")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	rc, _, errs := e.run("--watch-slack", "--env-file", p, "--duration", "50ms")
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	if !strings.Contains(errs, "env file is readable by group or others") && !broadPermsUnsupported() {
		t.Errorf("no permission warning: %s", errs)
	}
}

func broadPermsUnsupported() bool { return os.PathSeparator == '\\' }

func TestProcessEnvBeatsFile(t *testing.T) {
	e := newEnv(t) // process env: token, U123ABC, telegram
	p := writeEnv(t, "WAKELET_SLACK_USER_ID=UFILE1\nWAKELET_SLACK_TOKEN=xoxp-FILE-TOKEN\n")
	rc, _, errs := e.run("--watch-slack", "--env-file", p, "--duration", "50ms")
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errs)
	}
	if e.checkerArg != [2]string{testSlackTok, "U123ABC"} {
		t.Errorf("process env must win: %v", e.checkerArg)
	}
	// An empty process variable does not hide the file value.
	e.vars[envSlackUser] = ""
	if rc, _, errs = e.run("--watch-slack", "--env-file", p, "--duration", "50ms"); rc != 0 || e.checkerArg[1] != "UFILE1" {
		t.Errorf("rc=%d arg=%v stderr=%s", rc, e.checkerArg, errs)
	}
}

func TestMissingSettings(t *testing.T) {
	cases := []struct {
		drop string
		args []string
		rc   int
	}{
		{envSlackUser, []string{"--watch-slack"}, 2},
		{envSlackUser, []string{"--watch-slack", "--dry-run"}, 2},
		{envSlackToken, []string{"--watch-slack"}, 2},
		{envSlackToken, []string{"--watch-slack", "--dry-run"}, 2},
		{envTelegramTok, []string{"--watch-slack"}, 2},
		{envTelegramChat, []string{"--watch-slack"}, 2},
		{envTelegramTok, []string{"--watch-slack", "--dry-run", "--duration", "50ms"}, 0},
		{envTelegramChat, []string{"--watch-slack", "--dry-run", "--duration", "50ms"}, 0},
	}
	for _, c := range cases {
		e := newEnv(t)
		delete(e.vars, c.drop)
		rc, out, errs := e.run(c.args...)
		if rc != c.rc {
			t.Errorf("%s %v: rc=%d stderr=%s", c.drop, c.args, rc, errs)
			continue
		}
		if c.rc == 2 {
			want := c.drop + " must be set (in the environment or in the env file) when --watch-slack is used"
			if !strings.Contains(errs, want) {
				t.Errorf("%s: stderr=%q", c.drop, errs)
			}
		}
		assertNoSecrets(t, out, errs)
	}
}

func TestInvalidSettings(t *testing.T) {
	for _, c := range []struct{ k, v string }{
		{envSlackToken, "xoxp TEST"}, {envTelegramTok, "123:TEST\x01TOKEN"}, {envTelegramChat, "-1 2"}, {envSlackUser, "U12-3"},
	} {
		e := newEnv(t)
		e.vars[c.k] = c.v
		rc, _, errs := e.run("--watch-slack")
		if rc != 2 || !strings.Contains(errs, c.k) || strings.Contains(errs, c.v) {
			t.Errorf("%s: rc=%d stderr=%q", c.k, rc, errs)
		}
	}
}

func TestEnvFileErrors(t *testing.T) {
	e := newEnv(t)
	missing := filepath.Join(t.TempDir(), "missing.env")
	if rc, _, errs := e.run("--watch-slack", "--env-file", missing); rc != 2 || !strings.Contains(errs, "env file") {
		t.Errorf("explicit missing: rc=%d stderr=%s", rc, errs)
	}
	// A missing default file is silent.
	rc, _, errs := e.run("--watch-slack", "--duration", "50ms")
	if rc != 0 || strings.Contains(errs, "env file") {
		t.Errorf("default missing: rc=%d stderr=%s", rc, errs)
	}
	// A broken default file is an error and never leaks the value.
	e.envPath = writeEnv(t, "WAKELET_SLACK_TOKEN=\""+testSlackTok+"\n")
	rc, _, errs = e.run("--watch-slack", "--duration", "50ms")
	if rc != 2 || !strings.Contains(errs, "line 1: unterminated quoted value") {
		t.Errorf("broken default: rc=%d stderr=%s", rc, errs)
	}
	assertNoSecrets(t, errs)
	// A broken file is not read without --watch-slack.
	rc, _, errs = e.run("--awake", "--dry-run", "--duration", "50ms")
	if rc != 0 || strings.Contains(errs, "env file") {
		t.Errorf("--awake must not read the file: rc=%d stderr=%s", rc, errs)
	}
}

// TestEndToEndFakeServers wires the real Slack checker and Telegram notifier
// to local fake servers: no network is used.
func TestEndToEndFakeServers(t *testing.T) {
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testSlackTok {
			w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
			return
		}
		w.Write([]byte(`{"ok":true,"presence":"away"}`))
	}))
	defer slack.Close()
	var mu sync.Mutex
	var texts []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		if r.URL.Path == "/bot"+testTgTok+"/sendMessage" && r.PostForm.Get("chat_id") == testChat {
			texts = append(texts, r.PostForm.Get("text"))
		}
		mu.Unlock()
		w.Write([]byte(`{"ok":true}`))
	}))
	defer tg.Close()

	e := newEnv(t)
	d := e.deps()
	d.newChecker = func(token, userID string) monitor.Checker {
		return &monitor.SlackChecker{BaseURL: slack.URL, Token: token, UserID: userID}
	}
	d.newNotifier = func(token, chatID string) monitor.Notifier {
		return &monitor.TelegramNotifier{BaseURL: tg.URL, Token: token, ChatID: chatID}
	}
	var out, errb syncBuf
	rc := runWith([]string{"--watch-slack", "--slack-failures", "2", "--duration", "300ms"}, &out, &errb, d)
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(texts) != 2 || !strings.Contains(texts[0], "monitoring started") || !strings.Contains(texts[1], "Your Slack status is AWAY") {
		t.Fatalf("telegram got %q", texts)
	}
	assertNoSecrets(t, out.String(), errb.String())
}
