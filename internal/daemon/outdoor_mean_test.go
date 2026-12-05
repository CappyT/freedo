package daemon

// outdoor_mean_test: the window of the outdoor mean that the default curve
// follows. The readings and the clock are synthetic; the rig of
// flow_default_curve_test.go ticks the limits one 5 minute step at a time.

import (
	"testing"
	"time"
)

func (r *adaptRig) samples() int {
	n := 0
	for _, h := range r.d.outdoorHours {
		n += h.N
	}
	return n
}

func (r *adaptRig) mean() float64 {
	r.t.Helper()
	m := r.d.outdoorMean(r.clock.now())
	if m == nil {
		r.t.Fatal("no outdoor mean")
	}
	return *m
}

// TestOutdoorMeanTakesOneFreshSampleEachSlot: more ticks and pushes in one 5
// minute slot add no weight, and a stale reading adds no sample.
func TestOutdoorMeanTakesOneFreshSampleEachSlot(t *testing.T) {
	r := newDefaultCurveRig(t, nil)
	r.outdoor(10)
	r.run(adaptStep, nil)
	for range 10 {
		r.outdoor(30)
		r.d.tickFlowLimits(r.d.emu)
	}
	if got := r.samples(); got != 1 || r.mean() != 10 {
		t.Errorf("%d samples, mean %g, want the one sample of 10 C", got, r.mean())
	}
	r.run(3*time.Hour, nil) // the reading of 30 C goes stale an hour after its push
	if got := r.samples(); got != 13 {
		t.Errorf("%d samples, want 13: the first, then one each 5 minutes for the fresh hour, none after", got)
	}
}

// TestOutdoorMeanDropsHoursOlderThanADay: after a day at 20 C and a day at 0 C
// the mean is 0 C, and the window holds no hour older than 25 hours.
func TestOutdoorMeanDropsHoursOlderThanADay(t *testing.T) {
	r := newDefaultCurveRig(t, nil)
	r.run(24*time.Hour, func(time.Duration) { r.outdoor(20) })
	r.run(25*time.Hour, func(time.Duration) { r.outdoor(0) })
	if got := r.mean(); got != 0 {
		t.Errorf("mean %g, want 0", got)
	}
	if n := len(r.d.outdoorHours); n > 25 {
		t.Errorf("%d hours in the window, want 25 or fewer", n)
	}
}

// TestOutdoorMeanAfterTheClockStepsBack: the hours of a day at 15 C that now
// lie in the future stop counting when the clock steps back a day, so a cold
// spell after the step moves the mean and the limit. The first change waits for
// the interval after the change before the step, at a mean near -2 C, which
// gives 54 C. The hysteresis then holds 54 against 55.7 C.
func TestOutdoorMeanAfterTheClockStepsBack(t *testing.T) {
	r := newDefaultCurveRig(t, defaultFlowTiming)
	r.run(24*time.Hour, func(time.Duration) { r.outdoor(15) })
	r.clock.advance(-24 * time.Hour)
	r.run(20*time.Hour, func(time.Duration) { r.outdoor(-10) })
	if got := r.mean(); got > -8 {
		t.Errorf("mean %g, want the cold spell", got)
	}
	if r.served != 54 {
		t.Errorf("served %g, want 54", r.served)
	}
}

// TestOutdoorMeanStartsEmptyOnAnUnreadableWindow: the stored window is only a
// cache, so a value the daemon cannot read does not stop the start.
func TestOutdoorMeanStartsEmptyOnAnUnreadableWindow(t *testing.T) {
	store := newTestStore(t, t.TempDir()+"/state.db")
	if _, err := store.db.ExecContext(t.Context(), `INSERT OR REPLACE INTO meta (key, value) VALUES ('outdoor_hours', '[{')`); err != nil {
		t.Fatal(err)
	}
	r := newDefaultCurveRigOn(t, store, nil)
	if len(r.d.outdoorHours) != 0 {
		t.Fatalf("window %v, want empty", r.d.outdoorHours)
	}
	r.holdOutdoor(adaptStep, []float64{16}, 48)
	if got := r.mean(); got != 16 {
		t.Errorf("mean %g, want 16", got)
	}
}
