// Command wakelet keeps a virtual machine awake by simulating activity
// and/or watches the Slack presence of a user and reports it to Telegram.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"wakelet/internal/activity"
	"wakelet/internal/envfile"
	"wakelet/internal/monitor"
	"wakelet/internal/scheduler"
)

var version = "dev"

// Names of the supported configuration variables.
const (
	envSlackToken   = "WAKELET_SLACK_TOKEN"
	envSlackUser    = "WAKELET_SLACK_USER_ID"
	envTelegramTok  = "WAKELET_TELEGRAM_TOKEN"
	envTelegramChat = "WAKELET_TELEGRAM_CHAT_ID"
)

var envKeys = []string{envSlackToken, envSlackUser, envTelegramTok, envTelegramChat}

// dryRun is a Poker that only logs.
type dryRun struct {
	log  *slog.Logger
	mode string
	key  string
}

func (d dryRun) Name() string { return "dry-run" }
func (d dryRun) Poke(context.Context) error {
	d.log.Info("poke (dry-run)", "mode", d.mode, "key", d.key)
	return nil
}

// logNotifier is a Notifier that only logs (used with --dry-run).
type logNotifier struct{ log *slog.Logger }

func (n logNotifier) Notify(_ context.Context, text string) error {
	n.log.Info("would send telegram message", "text", text)
	return nil
}

// poker is a keep-awake actor: a scheduler.Poker that can be closed.
type poker interface {
	scheduler.Poker
	Close() error
}

// deps holds everything run needs from the outside world, so tests can
// replace it. The production values come from realDeps.
type deps struct {
	getenv         func(string) string
	defaultEnvPath string
	newChecker     func(token, userID string) monitor.Checker
	newNotifier    func(token, chatID string) monitor.Notifier
	newActor       func(mode activity.Mode, opts activity.Options) (poker, error)
	sleep          func(ctx context.Context, d time.Duration) error // nil = default
	now            func() time.Time                                 // nil = time.Now
}

func realDeps() deps {
	return deps{
		getenv:         os.Getenv,
		defaultEnvPath: ".env",
		newChecker: func(token, userID string) monitor.Checker {
			return &monitor.SlackChecker{Token: token, UserID: userID}
		},
		newNotifier: func(token, chatID string) monitor.Notifier {
			return &monitor.TelegramNotifier{Token: token, ChatID: chatID}
		},
		newActor: func(mode activity.Mode, opts activity.Options) (poker, error) {
			a, err := activity.New(mode, opts)
			if err != nil {
				return nil, err
			}
			return a, nil
		},
	}
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	return runWith(args, stdout, stderr, realDeps())
}

const helpHint = "run 'wakelet help' for usage"

// printHelp writes the full help text to w.
func printHelp(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprint(w, `Usage:
  wakelet [flags]
  wakelet help
  wakelet version

wakelet keeps a VM awake and/or watches your Slack presence; no mode is
enabled by default.

Commands:
  help      Print this help and exit
  version   Print the version and exit

Modes (at least one is required):
  wakelet --awake                 keep the machine awake
  wakelet --watch-slack           send a Telegram message when your Slack
                                  status becomes away, and when it is back
  wakelet --awake --watch-slack   both in one process
  Keep-awake flags: --interval --jitter --mode --key --immediate
    --max-errors --backend (they require --awake).
  Slack flags: --slack-interval --slack-timeout --slack-failures --env-file
    (they require --watch-slack).
  Common flags: --duration --dry-run --log-level --version --help.
  Migration: earlier versions kept the machine awake when started without
  flags; now that needs --awake.

Flags:
`)
	fs.VisitAll(func(f *flag.Flag) {
		name, usage := flag.UnquoteUsage(f)
		head := "  --" + f.Name
		if name != "" {
			head += " " + name
		}
		def := ""
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" && f.DefValue != "0s" {
			def = " (default " + f.DefValue + ")"
		}
		fmt.Fprintf(w, "%s\n        %s%s\n", head, usage, def)
	})
	fmt.Fprint(w, `  -h, --help
        Print this help and exit

Examples:
  wakelet --awake --dry-run
  wakelet --awake --mode key --key scrolllock --interval 1m --duration 8h
  wakelet --awake --mode inhibit
  wakelet --awake --immediate=false
  wakelet --watch-slack
  wakelet --awake --watch-slack --dry-run

Notes:
  Starting without --awake and --watch-slack is an error (exit code 2).
  The keep-awake interval must be at least 1s, and interval minus jitter must
  be at least 1s.
  --immediate=false is the only way to disable the action at start.
  On Linux the uinput backend needs access to /dev/uinput (see README).
  --watch-slack reads WAKELET_SLACK_TOKEN and WAKELET_SLACK_USER_ID (always),
  and WAKELET_TELEGRAM_TOKEN and WAKELET_TELEGRAM_CHAT_ID (not needed with
  --dry-run) from the environment or from the env file. A non-empty
  environment variable wins over the env file. The env file is read only
  with --watch-slack.
  --env-file and the --slack-* flags require --watch-slack; keep-awake flags
  require --awake.
  With --watch-slack --dry-run, Slack is really queried, but Telegram
  messages are only logged.
  A permanent Slack configuration error
  before the first successful Slack response
  stops the whole process with code 1, including --awake.
  Exit codes: 0 normal stop, 1 runtime error, 2 invalid usage.

More information: https://github.com/darmoise/wakelet
`)
}

var userIDRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// validSecret reports whether s has no whitespace or control characters.
func validSecret(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func runWith(args []string, stdout, stderr io.Writer, d deps) int {
	fs := flag.NewFlagSet("wakelet", flag.ContinueOnError)
	// Parse errors and help are reported manually below.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	var (
		awake     = fs.Bool("awake", false, "keep the machine awake (keep-awake mode)")
		watch     = fs.Bool("watch-slack", false, "watch your Slack presence and report to Telegram")
		interval  = fs.Duration("interval", 30*time.Second, "base interval between actions")
		jitter    = fs.Duration("jitter", 5*time.Second, "random deviation of the interval (+-)")
		modeS     = fs.String("mode", "both", "mouse, key, both or inhibit")
		keyS      = fs.String("key", activity.DefaultKey, "key to press: f13..f24, scrolllock, shift")
		duration  = fs.Duration("duration", 0, "stop after this time (0 = run until interrupted)")
		immediate = fs.Bool("immediate", true, "act right at start (disable with --immediate=false)")
		maxErrors = fs.Int("max-errors", 5, "stop after N consecutive errors (0 = unlimited)")
		backend   = fs.String("backend", "auto", "Linux input backend: auto, uinput or xdotool")
		slackIv   = fs.Duration("slack-interval", 60*time.Second, "time between Slack presence checks (>= 10s)")
		slackTo   = fs.Duration("slack-timeout", 10*time.Second, "timeout of one Slack check (>= 1s, less than --slack-interval)")
		slackFail = fs.Int("slack-failures", 3, "consecutive away readings before notifying (>= 1)")
		envPath   = fs.String("env-file", ".env", "read settings from this `PATH` (relative to the current directory; only with --watch-slack)")
		logLevel  = fs.String("log-level", "info", "debug, info, warn or error")
		dry       = fs.Bool("dry-run", false, "only log, do not touch the system")
		showVer   = fs.Bool("version", false, "print version and exit")
	)

	if len(args) > 0 {
		switch args[0] {
		case "help":
			printHelp(stdout, fs)
			return 0
		case "version":
			fmt.Fprintln(stdout, "wakelet", version)
			return 0
		}
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout, fs)
			return 0
		}
		fmt.Fprintln(stderr, "wakelet:", err)
		fmt.Fprintln(stderr, helpHint)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "wakelet: unknown command %q\n", fs.Arg(0))
		fmt.Fprintln(stderr, helpHint)
		return 2
	}
	if *showVer {
		fmt.Fprintln(stdout, "wakelet", version)
		return 0
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "wakelet:", err)
		return code
	}

	var lvl slog.Level
	switch strings.ToLower(*logLevel) {
	case "debug":
		lvl = slog.LevelDebug
	case "info":
		lvl = slog.LevelInfo
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		return fail(2, fmt.Errorf("invalid --log-level %q", *logLevel))
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: lvl}))

	// Flags of one mode must not be given without that mode.
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !*awake {
		for _, n := range []string{"interval", "jitter", "mode", "key", "immediate", "max-errors", "backend"} {
			if set[n] {
				return fail(2, fmt.Errorf("--%s requires --awake", n))
			}
		}
	}
	if !*watch {
		for _, n := range []string{"slack-interval", "slack-timeout", "slack-failures", "env-file"} {
			if set[n] {
				return fail(2, fmt.Errorf("--%s requires --watch-slack", n))
			}
		}
	}
	if !*awake && !*watch {
		return fail(2, errors.New("no mode selected: use --awake and/or --watch-slack (see 'wakelet help')"))
	}
	if *duration < 0 {
		return fail(2, fmt.Errorf("duration must be >= 0, got %v", *duration))
	}

	var (
		mode   activity.Mode
		key    activity.Key
		schCfg scheduler.Config
	)
	if *awake {
		var err error
		if mode, err = activity.ParseMode(*modeS); err != nil {
			return fail(2, err)
		}
		if key, err = activity.ParseKey(*keyS); err != nil {
			return fail(2, err)
		}
		switch *backend {
		case "auto", "uinput", "xdotool":
		default:
			return fail(2, fmt.Errorf("invalid --backend %q (want auto, uinput or xdotool)", *backend))
		}
		schCfg = scheduler.Config{
			Interval: *interval, Jitter: *jitter, Duration: *duration,
			Immediate: *immediate, MaxErrors: *maxErrors, Sleep: d.sleep,
		}
		if err := schCfg.Validate(); err != nil {
			return fail(2, err)
		}
		if runtime.GOOS == "windows" && *backend != "auto" {
			log.Warn("--backend is ignored on Windows", "backend", *backend)
		}
	}

	var (
		monCfg                    monitor.Config
		slackTok, slackUser       string
		telegramTok, telegramChat string
	)
	if *watch {
		monCfg = monitor.Config{
			Interval: *slackIv, Timeout: *slackTo, FailThreshold: *slackFail,
			Hostname: monitor.Hostname(), AnnounceStart: !*dry,
			Now: d.now, Sleep: d.sleep,
		}
		if err := monCfg.Validate(); err != nil {
			return fail(2, err)
		}
		lookup, err := loadEnv(set["env-file"], *envPath, d, log)
		if err != nil {
			return fail(2, err)
		}
		if slackTok, err = needSecret(lookup, envSlackToken); err != nil {
			return fail(2, err)
		}
		if slackUser, err = need(lookup, envSlackUser); err != nil {
			return fail(2, err)
		}
		if !userIDRe.MatchString(slackUser) {
			return fail(2, fmt.Errorf("%s is invalid (only letters and digits are allowed)", envSlackUser))
		}
		if !*dry {
			if telegramTok, err = needSecret(lookup, envTelegramTok); err != nil {
				return fail(2, err)
			}
			if telegramChat, err = needSecret(lookup, envTelegramChat); err != nil {
				return fail(2, err)
			}
		}
	}

	var actor poker
	if *awake {
		if *dry {
			actor = noClose{dryRun{log: log, mode: string(mode), key: key.Name}}
		} else {
			a, err := d.newActor(mode, activity.Options{Key: key.Name, Backend: *backend, Logger: log})
			if err != nil {
				if errors.Is(err, activity.ErrUnsupported) {
					return fail(2, err)
				}
				return fail(1, err)
			}
			defer a.Close()
			actor = a
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	attrs := []any{"version", version, "awake", *awake, "watch_slack", *watch}
	if *awake {
		attrs = append(attrs, "mode", mode, "key", key.Name, "interval", *interval, "jitter", *jitter, "dry_run", *dry)
	}
	if *watch {
		attrs = append(attrs, "slack_interval", *slackIv, "slack_timeout", *slackTo, "slack_failures", *slackFail, "dry_run", *dry)
	}
	log.Info("started", attrs...)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	// finished is called by every goroutine when it returns, whatever the
	// reason: the first error wins, and the others are stopped.
	finished := func(err error) {
		mu.Lock()
		if err != nil && firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
		cancel()
	}
	if *awake {
		wg.Add(1)
		go func() {
			defer wg.Done()
			finished(scheduler.Run(runCtx, schCfg, actor, log))
		}()
	}
	if *watch {
		var notifier monitor.Notifier
		if *dry {
			notifier = logNotifier{log: log}
		} else {
			notifier = d.newNotifier(telegramTok, telegramChat)
		}
		checker := d.newChecker(slackTok, slackUser)
		wg.Add(1)
		go func() {
			defer wg.Done()
			mctx := runCtx
			if !*awake && *duration > 0 {
				var c context.CancelFunc
				mctx, c = context.WithTimeout(runCtx, *duration)
				defer c()
			}
			err := monitor.Run(mctx, monCfg, checker, notifier, log)
			if runCtx.Err() == nil && errors.Is(mctx.Err(), context.DeadlineExceeded) {
				log.Info("duration elapsed", "duration", *duration)
			}
			finished(err)
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return fail(1, firstErr)
	}
	log.Info("stopped")
	return 0
}

// noClose adds a no-op Close to a Poker.
type noClose struct{ scheduler.Poker }

func (noClose) Close() error { return nil }

// loadEnv builds the lookup function: a non-empty process environment
// variable wins over the env file. It never calls os.Setenv.
func loadEnv(explicit bool, path string, d deps, log *slog.Logger) (func(string) string, error) {
	vars := map[string]string{}
	if !explicit {
		path = d.defaultEnvPath
	}
	f, err := envfile.Load(path)
	switch {
	case err == nil:
		vars = f.Vars
		log.Info("env file loaded", "path", path, "keys", len(vars))
		if f.BroadPerms {
			log.Warn("env file is readable by group or others; consider chmod 600", "path", path)
		}
		var ignored []string
		for k := range vars {
			known := false
			for _, w := range envKeys {
				known = known || k == w
			}
			if !known {
				ignored = append(ignored, k)
			}
		}
		if len(ignored) > 0 {
			log.Debug("env file keys ignored", "keys", ignored)
		}
	case !explicit && errors.Is(err, fs.ErrNotExist):
		// The default file is optional.
	default:
		return nil, fmt.Errorf("env file: %w", err)
	}
	return func(key string) string {
		if v := strings.TrimSpace(d.getenv(key)); v != "" {
			return v
		}
		return strings.TrimSpace(vars[key])
	}, nil
}

func need(lookup func(string) string, name string) (string, error) {
	v := lookup(name)
	if v == "" {
		return "", fmt.Errorf("%s must be set (in the environment or in the env file) when --watch-slack is used", name)
	}
	return v, nil
}

func needSecret(lookup func(string) string, name string) (string, error) {
	v, err := need(lookup, name)
	if err != nil {
		return "", err
	}
	if !validSecret(v) {
		return "", fmt.Errorf("%s is invalid (it must not contain whitespace or control characters)", name)
	}
	return v, nil
}
