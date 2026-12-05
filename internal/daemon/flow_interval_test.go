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

// restartedDefaultCurve serves 49 C at an outdoor temperature of 10 C, stores
// the state and starts a second rig on it: a daemon restart. The outdoor
// reading is gone. The rig has run one tick, as the engine does before the
// first push.
func restartedDefaultCurve(t *testing.T) *adaptRig {
	t.Helper()
	store := newTestStore(t, t.TempDir()+"/state.db")
	r := newDefaultCurveRigOn(t, store, defaultFlowTiming)
	r.holdOutdoor(adaptStep, []float64{10}, 49)
	r.d.saveEngineState(t.Context(), r.d.emu, "the restart test")
	if r.d.unsaved {
		t.Fatal("the desired state was not saved")
	}
	path := store.path
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	again := newDefaultCurveRigOn(t, newTestStore(t, path), defaultFlowTiming)
	again.clock.advance(r.clock.now().Sub(windowStart))
	again.d.started = again.clock.now()
	if got, _, _ := again.d.emu.ServedFlow(1); got != 49 {
		t.Fatalf("restored %g, want 49", got)
	}
	again.served = 49
	again.run(adaptStep, nil)
	return again
}

// TestFlowRestartKeepsTheServedValueUntilTheFirstPush: after a start no outdoor
// reading has arrived. That is no stale reading: the circuit keeps the value it
// had, and the first push of the same curve value writes nothing.
func TestFlowRestartKeepsTheServedValueUntilTheFirstPush(t *testing.T) {
	r := restartedDefaultCurve(t)
	r.run(30*time.Minute, nil)
	r.holdOutdoor(110*time.Minute, []float64{10}, 49)
	if len(r.writes) != 0 {
		t.Errorf("writes %v, want none: the fallback must not be served", r.writes)
	}
}

// TestFlowRestartFirstPushServesTheCurveAtOnce: the first value after a start
// ignores the interval, so a push that differs from the stored value is served
// at once. The outdoor mean keeps the 10 C sample from before the restart:
// with -5 C it is 2.5 C, which gives 52 C.
func TestFlowRestartFirstPushServesTheCurveAtOnce(t *testing.T) {
	r := restartedDefaultCurve(t)
	r.run(30*time.Minute, nil)
	r.holdOutdoor(adaptStep, []float64{-5}, 52)
	if len(r.writes) != 1 || r.writes[0].c != 52 {
		t.Errorf("writes %v, want 52 alone", r.writes)
	}
}

// TestFlowRestartWithoutPushFallsBackAfterMaxAge: with no push for the outdoor
// max age after the start, the stale fallback applies.
func TestFlowRestartWithoutPushFallsBackAfterMaxAge(t *testing.T) {
	r := restartedDefaultCurve(t)
	r.run(50*time.Minute, nil)
	if len(r.writes) != 0 {
		t.Fatalf("writes %v inside the max age, want none", r.writes)
	}
	r.run(15*time.Minute, nil)
	if len(r.writes) != 1 || r.writes[0].c != 56 {
		t.Errorf("writes %v, want the fallback 56 once the max age passed", r.writes)
	}
}

// TestFlowStaleLoweringStillWaitsForTheInterval: only the change to the
// fallback passes the interval while the reading is stale. A cut of the
// adaptation that stays above it waits for the interval.
func TestFlowStaleLoweringStillWaitsForTheInterval(t *testing.T) {
	r := newAdaptRig(t, nil, func(in *tado.Install) {
		defaultFlowTiming(in)
		on := true
		in.Options.FlowDefaultCurve = &on
	})
	r.holdOutdoor(adaptStep, []float64{10}, 49)
	r.run(70*time.Minute, nil)
	if o := r.d.freshOutdoor(r.in.Options, r.clock.now()); o != nil {
		t.Fatalf("the reading is still fresh: %g", *o)
	}
	n, last := len(r.writes), r.d.flowChanged[1]
	r.d.flowAdapt[1] = &flowAdapt{c: 46, at: r.clock.now(), reason: adaptSatisfied, rooms: map[int]shortRoom{}}
	r.run(30*time.Minute, nil)
	if len(r.writes) != n {
		t.Fatalf("writes %v, want the cut to 46 to wait for the interval", r.writes)
	}
	r.run(3*time.Hour, nil)
	if len(r.writes) != n+1 || r.writes[n].c != 46 {
		t.Fatalf("writes %v, want the cut to 46 once", r.writes)
	}
	if gap := r.writes[n].at.Sub(last); gap < 2*time.Hour {
		t.Errorf("the cut came %s after the last change, want it after the 2 hour interval", gap)
	}
}
