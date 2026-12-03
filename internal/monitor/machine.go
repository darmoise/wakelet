package monitor

import "time"

// Obs is one observation of the presence.
type Obs int

const (
	ObsUnknown Obs = iota // the check failed; says nothing about presence
	ObsActive
	ObsAway
)

// EventKind is the kind of a state-change event.
type EventKind int

const (
	EventAway EventKind = iota + 1
	EventActive
)

// Event is a confirmed state change.
type Event struct {
	Kind     EventKind
	At       time.Time     // tick that confirmed the change
	Since    time.Time     // start of the away period (first away reading)
	Downtime time.Duration // EventActive only: At - Since, never negative
	Approx   bool          // the machine was probably suspended in between
}

type state int

const (
	stUnknown state = iota
	stActive
	stAway
)

// returnThreshold is the number of consecutive active readings that end an
// away period.
const returnThreshold = 2

// Machine is the pure presence state machine: no network, no clock.
type Machine struct {
	threshold int
	gapLimit  time.Duration

	st        state
	awayRun   int
	activeRun int
	runSince  time.Time // time of the first reading of the current away series
	since     time.Time // start of the confirmed away period
	approx    bool

	last    time.Time
	hasLast bool
}

// NewMachine returns a machine that reports away after failThreshold
// consecutive away readings. A gap between tick starts greater than
// 3*interval+timeout is treated as a suspend of the machine.
func NewMachine(failThreshold int, interval, timeout time.Duration) *Machine {
	return &Machine{threshold: failThreshold, gapLimit: 3*interval + timeout}
}

// Observe feeds the reading taken at tickStart (the start of the tick,
// before the check and before any sending) and returns resulting events.
func (m *Machine) Observe(tickStart time.Time, obs Obs) []Event {
	t := tickStart.Round(0) // wall clock only: a suspend must be visible
	if m.hasLast && t.Sub(m.last) > m.gapLimit {
		m.awayRun, m.activeRun = 0, 0
		if m.st == stAway {
			m.approx = true
		}
	}
	m.last, m.hasLast = t, true

	switch obs {
	case ObsActive:
		m.awayRun = 0
		switch m.st {
		case stUnknown:
			m.st = stActive
		case stAway:
			m.activeRun++
			if m.activeRun >= returnThreshold {
				ev := Event{Kind: EventActive, At: t, Since: m.since, Approx: m.approx}
				if d := t.Sub(m.since); d > 0 {
					ev.Downtime = d
				}
				m.st, m.activeRun, m.approx = stActive, 0, false
				return []Event{ev}
			}
		}
	case ObsAway:
		m.activeRun = 0
		if m.st == stAway {
			return nil
		}
		m.awayRun++
		if m.awayRun == 1 {
			m.runSince = t
		}
		if m.awayRun >= m.threshold {
			m.st, m.awayRun = stAway, 0
			m.since, m.approx = m.runSince, false
			return []Event{{Kind: EventAway, At: t, Since: m.since}}
		}
	}
	return nil
}
