package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// Config describes the monitoring policy.
type Config struct {
	Interval      time.Duration // time between checks (>= 10s)
	Timeout       time.Duration // per-check timeout (>= 1s, < Interval)
	FailThreshold int           // consecutive away readings before notifying (>= 1)
	Hostname      string        // shown in messages; default "unknown-host"
	AnnounceStart bool          // send a "monitoring started" message

	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
	// Sleep waits for d or until ctx is done (then returns ctx.Err()).
	Sleep func(ctx context.Context, d time.Duration) error
}

// Validate checks the configuration.
func (c Config) Validate() error {
	switch {
	case c.Interval < 10*time.Second:
		return fmt.Errorf("slack-interval must be >= 10s, got %v", c.Interval)
	case c.Timeout < time.Second:
		return fmt.Errorf("slack-timeout must be >= 1s, got %v", c.Timeout)
	case c.Timeout >= c.Interval:
		return fmt.Errorf("slack-timeout must be less than slack-interval, got %v and %v", c.Timeout, c.Interval)
	case c.FailThreshold < 1:
		return fmt.Errorf("slack-failures must be >= 1, got %d", c.FailThreshold)
	}
	return nil
}

const (
	maxQueue   = 10
	lateSuffix = " (delivered late, event time above)"
)

type queued struct {
	text   string
	tick   int  // tick in which the message was queued
	plain  bool // never gets the "delivered late" suffix
	failed bool
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run checks the presence every cfg.Interval and sends Telegram messages on
// confirmed changes. It returns nil when ctx is cancelled and an error only
// for a permanent Slack configuration error before the first successful
// Slack response.
//
// A tick start is recorded before the check and before any sending, so slow
// deliveries do not look like a suspend. With the minimum interval (10s) a
// delivery slower than about 3*interval can still look like one; that rare
// case only resets the series counters and marks a later downtime as
// approximate.
func Run(ctx context.Context, cfg Config, checker Checker, notifier Notifier, log *slog.Logger) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	now, sleep, host := cfg.Now, cfg.Sleep, cfg.Hostname
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = defaultSleep
	}
	if host == "" {
		host = "unknown-host"
	}

	m := NewMachine(cfg.FailThreshold, cfg.Interval, cfg.Timeout)
	var (
		queue                         []queued
		tick                          int
		everOK, problemNotified       bool
		notBeforeCheck, notBeforeSend time.Time
	)
	defer func() {
		if n := len(queue); n > 0 {
			log.Warn(fmt.Sprintf("%d undelivered telegram message(s) dropped", n))
		}
	}()
	enqueue := func(text string, plain bool) {
		queue = append(queue, queued{text: text, tick: tick, plain: plain})
		if len(queue) > maxQueue {
			drop := len(queue) - maxQueue
			queue = queue[drop:]
			log.Warn("telegram queue full, oldest messages dropped", "dropped", drop)
		}
	}
	flush := func() {
		for len(queue) > 0 {
			if now().Before(notBeforeSend) {
				log.Debug("telegram sending postponed", "until", notBeforeSend)
				return
			}
			q := queue[0]
			text := q.text
			if !q.plain && (q.failed || q.tick != tick) {
				text += lateSuffix
			}
			err := notifier.Notify(ctx, text)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				queue[0].failed = true
				log.Warn("telegram send failed", "err", err, "queued", len(queue))
				var se *SendError
				if errors.As(err, &se) && se.RetryAfter > 0 {
					notBeforeSend = now().Add(clampRetry(se.RetryAfter))
				}
				return // keep order: retry this and the rest on the next tick
			}
			queue = queue[1:]
		}
	}

	if cfg.AnnounceStart {
		enqueue(fmt.Sprintf("wakelet: Slack presence monitoring started on %s.", host), true)
	}
	for {
		tick++
		tickStart := now()
		obs := ObsUnknown
		if tickStart.Before(notBeforeCheck) {
			log.Debug("slack check skipped (rate limited)", "until", notBeforeCheck)
		} else {
			cctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
			p, err := checker.Check(cctx)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			switch {
			case err == nil:
				everOK, problemNotified = true, false
				if p == Away {
					obs = ObsAway
				} else {
					obs = ObsActive
				}
				log.Debug("slack presence", "presence", string(p))
			default:
				var ce *CheckError
				errors.As(err, &ce)
				if ce != nil && ce.Permanent {
					if !everOK {
						return fatalError(ce.Code)
					}
					if !problemNotified {
						problemNotified = true
						log.Warn("slack presence check failed permanently", "code", ce.Code)
						enqueue(fmt.Sprintf("Cannot check Slack presence: %s. Check your Slack token and user id.", ce.Code), false)
					} else {
						log.Debug("slack presence check still failing", "code", ce.Code)
					}
					break
				}
				log.Warn("slack presence check failed", "err", err)
				if ce != nil && ce.RetryAfter > 0 {
					notBeforeCheck = now().Add(clampRetry(ce.RetryAfter))
				}
			}
		}

		for _, ev := range m.Observe(tickStart, obs) {
			switch ev.Kind {
			case EventAway:
				log.Info("slack status changed", "state", "away")
			case EventActive:
				log.Info("slack status changed", "state", "active", "away_for", ev.Downtime)
			}
			enqueue(eventText(ev, host), false)
		}
		flush()
		if ctx.Err() != nil {
			return nil
		}

		wait := cfg.Interval - now().Sub(tickStart)
		if wait < 0 {
			wait = 0
		}
		if err := sleep(ctx, wait); err != nil || ctx.Err() != nil {
			return nil
		}
	}
}

func eventText(ev Event, host string) string {
	switch ev.Kind {
	case EventAway:
		return fmt.Sprintf("Your Slack status is AWAY (detected at %s, host: %s).", fmtTime(ev.At), host)
	default:
		dur := ev.Downtime.Round(time.Second)
		if ev.Approx {
			return fmt.Sprintf("Your Slack status is back to ACTIVE at %s (host: %s). Was away for about %s (this machine was probably suspended in between).",
				fmtTime(ev.At), host, dur)
		}
		return fmt.Sprintf("Your Slack status is back to ACTIVE at %s (host: %s). Was away for %s.",
			fmtTime(ev.At), host, dur)
	}
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Hostname returns os.Hostname() or "unknown-host".
func Hostname() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "unknown-host"
}
