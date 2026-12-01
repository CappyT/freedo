package daemon

import (
	"testing"
	"time"

	"freedo/tado"
)

// defaultFlowTiming gives the rig the default hysteresis and minimum interval.
func defaultFlowTiming(in *tado.Install) {
	in.Options.FlowHysteresisC, in.Options.FlowMinIntervalSec = nil, nil
}

// TestFlowFirstValueAfterStartIgnoresTheInterval: the minimum interval spaces
// the steps of a curve. The first value after a daemon start is served at once.
// The next step waits for the interval.
func TestFlowFirstValueAfterStartIgnoresTheInterval(t *testing.T) {
	r := newDefaultCurveRig(t, defaultFlowTiming)
	r.holdOutdoor(adaptStep, []float64{16}, 48)
	if len(r.writes) != 1 {
		t.Fatalf("writes %v, want the first value at once", r.writes)
	}
	r.holdOutdoor(time.Hour, []float64{-5}, 48)
	r.holdOutdoor(50*time.Minute, []float64{-5}, 48)
	r.holdOutdoor(15*time.Minute, []float64{-5}, 54)
	if len(r.writes) != 2 {
		t.Fatalf("writes %v, want 48 and 56", r.writes)
	}
	if gap := r.writes[1].at.Sub(r.writes[0].at); gap < 2*time.Hour {
		t.Errorf("the writes are %s apart, want the second after the 2 hour interval", gap)
	}
}

// TestFlowStaleOutdoorFallsBackAtOnce: the return to the manual limit after the
// outdoor reading went stale does not wait for the minimum interval.
func TestFlowStaleOutdoorFallsBackAtOnce(t *testing.T) {
	r := newDefaultCurveRig(t, defaultFlowTiming)
	r.holdOutdoor(adaptStep, []float64{16}, 48)
	r.run(70*time.Minute, nil)
	if o := r.d.freshOutdoor(r.in.Options, r.clock.now()); o != nil {
		t.Fatalf("the reading is still fresh: %g", *o)
	}
	if got, _, _ := r.d.emu.ServedFlow(1); got != 56 {
		t.Fatalf("served %g, want the fallback to 56", got)
	}
	if len(r.writes) != 2 {
		t.Fatalf("writes %v, want 48 and 56", r.writes)
	}
	if gap := r.writes[1].at.Sub(r.writes[0].at); gap >= 2*time.Hour {
		t.Errorf("the writes are %s apart, want the fallback inside the 2 hour interval", gap)
	}
}

// TestFlowAdaptRaiseIgnoresTheInterval: a room that stays cold raises the limit
// at once, inside the interval of the last change.
func TestFlowAdaptRaiseIgnoresTheInterval(t *testing.T) {
	r := newAdaptRig(t, nil, defaultFlowTiming)
	r.target(adaptValve3, 3, 21)
	r.startAt(44)
	r.d.flowChanged[1] = r.clock.now()
	stuck := func(time.Duration) { r.report(adaptValve3, 3, 19.5, 100) }
	r.run(50*time.Minute, stuck)
	r.wantAdapted("short for 50 minutes", 44, 44)
	r.run(20*time.Minute, stuck)
	r.wantAdapted("short for an hour", 48, 48)
	if len(r.writes) == 0 {
		t.Fatal("no write")
	}
	if gap := r.writes[0].at.Sub(windowStart); gap >= 2*time.Hour {
		t.Errorf("the raise came %s after the last change, want it inside the 2 hour interval", gap)
	}
}
