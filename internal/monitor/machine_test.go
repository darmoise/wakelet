package monitor

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)

type step struct {
	obs  Obs
	at   time.Duration // offset from t0
	want EventKind     // 0 = no event
}

func TestMachine(t *testing.T) {
	const iv = 60 * time.Second
	A, W, U := ObsActive, ObsAway, ObsUnknown
	cases := []struct {
		name  string
		n     int
		steps []step
	}{
		{"first active is silent", 3, []step{{A, 0, 0}, {A, iv, 0}}},
		{"N-1 away then active: no event", 3, []step{{A, 0, 0}, {W, iv, 0}, {W, 2 * iv, 0}, {A, 3 * iv, 0}, {A, 4 * iv, 0}}},
		{"exactly one away event, no spam", 3, []step{{A, 0, 0}, {W, iv, 0}, {W, 2 * iv, 0}, {W, 3 * iv, EventAway}, {W, 4 * iv, 0}, {W, 5 * iv, 0}}},
		{"return after two actives", 2, []step{{A, 0, 0}, {W, iv, 0}, {W, 2 * iv, EventAway}, {A, 3 * iv, 0}, {A, 4 * iv, EventActive}, {A, 5 * iv, 0}}},
		{"interrupted return", 1, []step{{W, 0, EventAway}, {A, iv, 0}, {W, 2 * iv, 0}, {A, 3 * iv, 0}, {A, 4 * iv, EventActive}}},
		{"start with away", 2, []step{{W, 0, 0}, {W, iv, EventAway}, {A, 2 * iv, 0}, {A, 3 * iv, EventActive}}},
		{"unknown keeps counters", 3, []step{{W, 0, 0}, {U, iv, 0}, {W, 2 * iv, 0}, {U, 3 * iv, 0}, {W, 4 * iv, EventAway}, {U, 5 * iv, 0}, {A, 6 * iv, 0}, {U, 7 * iv, 0}, {A, 8 * iv, EventActive}}},
		{"away resets active series", 2, []step{{W, 0, 0}, {W, iv, EventAway}, {A, 2 * iv, 0}, {W, 3 * iv, 0}, {A, 4 * iv, 0}, {A, 5 * iv, EventActive}}},
		{"active resets away series", 2, []step{{A, 0, 0}, {W, iv, 0}, {A, 2 * iv, 0}, {W, 3 * iv, 0}, {A, 4 * iv, 0}}},
	}
	for _, c := range cases {
		m := NewMachine(c.n, iv, 10*time.Second)
		for i, s := range c.steps {
			evs := m.Observe(t0.Add(s.at), s.obs)
			if s.want == 0 && len(evs) != 0 || s.want != 0 && (len(evs) != 1 || evs[0].Kind != s.want) {
				t.Fatalf("%s: step %d: events %+v, want kind %d", c.name, i, evs, s.want)
			}
		}
	}
}

func TestMachineDowntime(t *testing.T) {
	const iv = 60 * time.Second
	m := NewMachine(2, iv, 10*time.Second)
	m.Observe(t0, ObsActive)
	m.Observe(t0.Add(iv), ObsAway)
	ev := m.Observe(t0.Add(2*iv), ObsAway)
	if len(ev) != 1 || !ev[0].Since.Equal(t0.Add(iv)) || !ev[0].At.Equal(t0.Add(2*iv)) {
		t.Fatalf("away: %+v", ev)
	}
	m.Observe(t0.Add(3*iv), ObsActive)
	ev = m.Observe(t0.Add(4*iv), ObsActive)
	if len(ev) != 1 || ev[0].Downtime != 3*iv || ev[0].Approx {
		t.Fatalf("active: %+v", ev)
	}
}

func TestMachineGapAfterSleep(t *testing.T) {
	const iv = 60 * time.Second
	// A gap above 3*interval+timeout resets the series.
	m := NewMachine(3, iv, 10*time.Second)
	m.Observe(t0, ObsAway)
	m.Observe(t0.Add(iv), ObsAway)
	if ev := m.Observe(t0.Add(iv+time.Hour), ObsAway); len(ev) != 0 {
		t.Fatalf("series must be reset by a gap: %+v", ev)
	}
	// Exactly at the limit is not a gap.
	m = NewMachine(2, iv, 10*time.Second)
	m.Observe(t0, ObsAway)
	if ev := m.Observe(t0.Add(3*iv+10*time.Second), ObsAway); len(ev) != 1 {
		t.Fatalf("limit is not a gap: %+v", ev)
	}

	// In away: the gap resets the return series and marks the downtime approximate.
	m = NewMachine(1, iv, 10*time.Second)
	m.Observe(t0, ObsAway)
	m.Observe(t0.Add(iv), ObsActive)
	if ev := m.Observe(t0.Add(iv+time.Hour), ObsActive); len(ev) != 0 {
		t.Fatalf("return series must be reset: %+v", ev)
	}
	ev := m.Observe(t0.Add(iv+time.Hour+iv), ObsActive)
	if len(ev) != 1 || !ev[0].Approx || ev[0].Downtime != time.Hour+iv+iv {
		t.Fatalf("approx event: %+v", ev)
	}
	// The next away period is exact again.
	m.Observe(t0.Add(4*time.Hour), ObsAway)
	m.Observe(t0.Add(4*time.Hour+iv), ObsActive)
	ev = m.Observe(t0.Add(4*time.Hour+2*iv), ObsActive)
	if len(ev) != 1 || ev[0].Approx {
		t.Fatalf("second period: %+v", ev)
	}
}

func TestMachineNegativeDowntime(t *testing.T) {
	const iv = 60 * time.Second
	m := NewMachine(1, iv, 10*time.Second)
	m.Observe(t0, ObsAway)
	m.Observe(t0.Add(-time.Hour), ObsActive) // the wall clock went back
	ev := m.Observe(t0.Add(-time.Hour+iv), ObsActive)
	if len(ev) != 1 || ev[0].Downtime != 0 {
		t.Fatalf("%+v", ev)
	}
}
