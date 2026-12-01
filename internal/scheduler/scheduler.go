// Package scheduler runs a Poker periodically with a randomized interval.
// It contains no platform-specific code.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"time"
)

// Poker performs one "activity" action.
type Poker interface {
	Name() string
	Poke(context.Context) error
}

// Config describes the scheduling policy.
type Config struct {
	Interval  time.Duration // base delay between pokes
	Jitter    time.Duration // delay is Interval +- Jitter
	Duration  time.Duration // total run time; 0 = unlimited
	Immediate bool          // poke right away, without the first wait
	MaxErrors int           // consecutive errors before giving up; 0 = unlimited

	// Rand returns a value in [0,1). Defaults to math/rand.Float64.
	Rand func() float64
	// Sleep waits for d or until ctx is done (then returns ctx.Err()).
	// Defaults to a timer-based implementation.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Validate checks the configuration.
func (c Config) Validate() error {
	switch {
	case c.Interval < time.Second:
		return fmt.Errorf("interval must be >= 1s, got %v", c.Interval)
	case c.Jitter < 0:
		return fmt.Errorf("jitter must be >= 0, got %v", c.Jitter)
	case c.Interval-c.Jitter < time.Second:
		return fmt.Errorf("interval - jitter must be >= 1s, got %v", c.Interval-c.Jitter)
	case c.MaxErrors < 0:
		return fmt.Errorf("max-errors must be >= 0, got %d", c.MaxErrors)
	case c.Duration < 0:
		return fmt.Errorf("duration must be >= 0, got %v", c.Duration)
	}
	return nil
}

// NextDelay returns interval-jitter + rnd*2*jitter, rnd in [0,1].
func NextDelay(interval, jitter time.Duration, rnd float64) time.Duration {
	return interval - jitter + time.Duration(rnd*float64(2*jitter))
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

// Run pokes p until ctx is cancelled (returns nil), Duration elapses
// (returns nil), or MaxErrors consecutive errors happen (returns an error).
func Run(ctx context.Context, cfg Config, p Poker, log *slog.Logger) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	rnd := cfg.Rand
	if rnd == nil {
		rnd = rand.Float64
	}
	sleep := cfg.Sleep
	if sleep == nil {
		sleep = defaultSleep
	}
	parent := ctx
	if cfg.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.Duration)
		defer cancel()
	}
	// finish maps a context error to a normal stop.
	finish := func(err error) error {
		if parent.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			log.Info("duration elapsed", "duration", cfg.Duration)
		}
		return nil
	}

	var delay time.Duration
	if !cfg.Immediate {
		delay = NextDelay(cfg.Interval, cfg.Jitter, rnd())
	}
	fails := 0
	for {
		if delay > 0 {
			if err := sleep(ctx, delay); err != nil {
				return finish(err)
			}
		}
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		err := p.Poke(ctx)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return finish(cerr)
			}
			fails++
			log.Warn("poke failed", "actor", p.Name(), "err", err, "consecutive", fails)
			if cfg.MaxErrors > 0 && fails >= cfg.MaxErrors {
				return fmt.Errorf("%d consecutive errors, last: %w", fails, err)
			}
		} else {
			fails = 0
		}
		delay = NextDelay(cfg.Interval, cfg.Jitter, rnd())
		if err == nil {
			log.Info("poke", "actor", p.Name(), "next_in", delay)
		}
	}
}
