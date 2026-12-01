// Command wakelet keeps a virtual machine awake by simulating activity.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"wakelet/internal/activity"
	"wakelet/internal/scheduler"
)

var version = "dev"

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

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const helpHint = "run 'wakelet help' for usage"

// printHelp writes the full help text to w.
func printHelp(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprint(w, `Usage:
  wakelet [flags]
  wakelet help
  wakelet version

wakelet keeps a virtual machine awake by simulating user activity.

Commands:
  help      Print this help and exit
  version   Print the version and exit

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
  wakelet --dry-run
  wakelet --mode key --key scrolllock --interval 1m --duration 8h
  wakelet --mode inhibit
  wakelet --immediate=false

Notes:
  The interval must be at least 1s, and interval minus jitter must be at
  least 1s.
  --immediate=false is the only way to disable the action at start.
  On Linux the uinput backend needs access to /dev/uinput (see README).
  Exit codes: 0 normal stop, 1 runtime error, 2 invalid usage.

More information: https://github.com/darmoise/wakelet
`)
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("wakelet", flag.ContinueOnError)
	// Parse errors and help are reported manually below.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	var (
		interval  = fs.Duration("interval", 30*time.Second, "base interval between actions")
		jitter    = fs.Duration("jitter", 5*time.Second, "random deviation of the interval (+-)")
		modeS     = fs.String("mode", "both", "mouse, key, both or inhibit")
		keyS      = fs.String("key", activity.DefaultKey, "key to press: f13..f24, scrolllock, shift")
		duration  = fs.Duration("duration", 0, "stop after this time (0 = run until interrupted)")
		immediate = fs.Bool("immediate", true, "act right at start (disable with --immediate=false)")
		maxErrors = fs.Int("max-errors", 5, "stop after N consecutive errors (0 = unlimited)")
		backend   = fs.String("backend", "auto", "Linux input backend: auto, uinput or xdotool")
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

	mode, err := activity.ParseMode(*modeS)
	if err != nil {
		return fail(2, err)
	}
	key, err := activity.ParseKey(*keyS)
	if err != nil {
		return fail(2, err)
	}
	switch *backend {
	case "auto", "uinput", "xdotool":
	default:
		return fail(2, fmt.Errorf("invalid --backend %q (want auto, uinput or xdotool)", *backend))
	}
	cfg := scheduler.Config{
		Interval: *interval, Jitter: *jitter, Duration: *duration,
		Immediate: *immediate, MaxErrors: *maxErrors,
	}
	if err := cfg.Validate(); err != nil {
		return fail(2, err)
	}
	if runtime.GOOS == "windows" && *backend != "auto" {
		log.Warn("--backend is ignored on Windows", "backend", *backend)
	}

	var poker scheduler.Poker
	if *dry {
		poker = dryRun{log: log, mode: string(mode), key: key.Name}
	} else {
		actor, err := activity.New(mode, activity.Options{Key: key.Name, Backend: *backend, Logger: log})
		if err != nil {
			if errors.Is(err, activity.ErrUnsupported) {
				return fail(2, err)
			}
			return fail(1, err)
		}
		defer actor.Close()
		poker = actor
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("started", "version", version, "mode", mode, "key", key.Name, "interval", *interval, "jitter", *jitter, "dry_run", *dry)
	if err := scheduler.Run(ctx, cfg, poker, log); err != nil {
		return fail(1, err)
	}
	log.Info("stopped")
	return 0
}
