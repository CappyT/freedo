package daemon

import (
	"net/http"
	"testing"
	"time"

	"freedo/tado"
)

// TestZoneMeasurePushDue: the change mode pushes when the temperature moved by
// more than 0.10 C or the demand by more than 10 points since the last push, as
// the owner firmware does, and at least every 5 minutes. The minute mode keeps its rule: a push when the measure changed or
// a minute passed.
func TestZoneMeasurePushDue(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	pushed := func() *zoneOwner {
		return &zoneOwner{pushedAt: t0, pushedCenti: 2000, pushedPct: 40}
	}
	for _, tc := range []struct {
		name  string
		mode  string
		tempC float64
		pct   int
		step  bool // the measure changed in the step
		at    time.Duration
		want  bool
	}{
		{"change: first push", "first", 20, 40, false, time.Minute, true},
		{"change: unchanged", tado.MeasurePushChange, 20, 40, false, time.Minute, false},
		{"change: 0.09 C up", tado.MeasurePushChange, 20.09, 40, false, time.Minute, false},
		{"change: 0.10 C up", tado.MeasurePushChange, 20.10, 40, false, time.Minute, false},
		{"change: 0.11 C up", tado.MeasurePushChange, 20.11, 40, false, time.Minute, true},
		{"change: 0.10 C down", tado.MeasurePushChange, 19.90, 40, false, time.Minute, false},
		{"change: 0.11 C down", tado.MeasurePushChange, 19.89, 40, false, time.Minute, true},
		{"change: 9 points up", tado.MeasurePushChange, 20, 49, false, time.Minute, false},
		{"change: 10 points up", tado.MeasurePushChange, 20, 50, false, time.Minute, false},
		{"change: 11 points up", tado.MeasurePushChange, 20, 51, false, time.Minute, true},
		{"change: 10 points down", tado.MeasurePushChange, 20, 30, false, time.Minute, false},
		{"change: 11 points down", tado.MeasurePushChange, 20, 29, false, time.Minute, true},
		{"change: 1 point is a step change only", tado.MeasurePushChange, 20, 41, true, time.Minute, false},
		{"change: 4m59s unchanged", tado.MeasurePushChange, 20, 40, false, 4*time.Minute + 59*time.Second, false},
		{"change: 5m unchanged", tado.MeasurePushChange, 20, 40, false, 5 * time.Minute, true},
		{"minute: unchanged within a minute", tado.MeasurePushMinute, 20, 40, false, 30 * time.Second, false},
		{"minute: unchanged after a minute", tado.MeasurePushMinute, 20, 40, false, time.Minute, true},
		{"minute: 1 point at once", tado.MeasurePushMinute, 20, 41, true, 10 * time.Second, true},
	} {
		x := pushed()
		if tc.mode == "first" {
			x, tc.mode = &zoneOwner{}, tado.MeasurePushChange
		}
		if got := x.pushDue(tc.mode, tc.tempC, tc.pct, tc.step, t0.Add(tc.at)); got != tc.want {
			t.Errorf("%s: pushDue = %t, want %t", tc.name, got, tc.want)
		}
	}
}

// TestZoneMeasurePushChangeEnds: a demand of 0 or 100 always passes when it
// differs from the last pushed demand, as in the owner firmware, so a zone
// that reaches its setpoint or goes to full demand does not wait 5 minutes. The
// same demand again does not pass.
func TestZoneMeasurePushChangeEnds(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		pushed int
		pct    int
		want   bool
	}{
		{"8 to 0", 8, 0, true},
		{"95 to 100", 95, 100, true},
		{"1 to 0", 1, 0, true},
		{"99 to 100", 99, 100, true},
		{"0 to 5", 0, 5, false},
		{"100 to 95", 100, 95, false},
		{"0 to 0", 0, 0, false},
		{"100 to 100", 100, 100, false},
		{"3 to 5", 3, 5, false},
	} {
		x := &zoneOwner{pushedAt: t0, pushedCenti: 2000, pushedPct: tc.pushed}
		if got := x.pushDue(tado.MeasurePushChange, 20, tc.pct, false, t0.Add(time.Minute)); got != tc.want {
			t.Errorf("%s: pushDue = %t, want %t", tc.name, got, tc.want)
		}
	}
}

// TestZoneMeasurePushChangeMode: an owned zone in the change mode holds a
// measure that moved by 0.10 C or less, pushes at more than 0.10 C, and pushes
// an unchanged one after 5 minutes. The room stays above the setpoint, so the
// demand stays 0.
func TestZoneMeasurePushChangeMode(t *testing.T) {
	a := newInstallAPIOn(t, windowInstall(t, func(in *tado.Install) {
		in.Options.ZoneOwners = map[int]string{3: tado.ZoneOwnerCoordinator}
		in.Options.ZoneMeasurePushes = map[int]string{3: tado.MeasurePushChange}
	}))
	stored := loadStored(t, a)
	clock := newTestClock(windowStart)
	d, url := newWindowDaemon(t, stored, clock, a.store)
	var view map[string]any
	if code := postJSON(t, http.MethodPut, url+"/api/zones/3/schedule",
		allDayProgram(map[string]any{"minute": 0, "setpoint_c": 19.5}), &view); code != http.StatusOK {
		t.Fatalf("schedule: code=%d %v", code, view)
	}
	seedBlock(t, d, stored, earlyValve, 3)
	valve := wireOf(t, stored, earlyValve)
	step := func(tempC float64) int {
		t.Helper()
		if code := postJSON(t, http.MethodPost, url+"/api/zones/3/temperature", map[string]any{"tempC": tempC}, &view); code != http.StatusOK {
			t.Fatalf("temperature %v: code=%d %v", tempC, code, view)
		}
		clock.advance(time.Minute)
		if _, err := d.do(func(e *tado.EmuState) (any, error) { d.tickZoneOwners(e); return nil, nil }); err != nil {
			t.Fatal(err)
		}
		n := pending(t, d, valve)
		for range n {
			takeMeasure(t, d, stored, valve)
		}
		return n
	}
	for _, tc := range []struct {
		what  string
		tempC float64
		want  int
	}{
		{"the first step", 20.00, 1},
		{"0.05 C above the last push", 20.05, 0},
		{"0.09 C above the last push", 20.09, 0},
		{"0.10 C above the last push", 20.10, 0},
		{"0.11 C above the last push", 20.11, 1},
		{"0.04 C above the new push", 20.15, 0},
		{"0.06 C below the new push", 20.05, 0},
		{"the pushed value, 3 minutes after the last push", 20.11, 0},
		{"the pushed value, 4 minutes after the last push", 20.11, 0},
		{"the pushed value, 5 minutes after the last push", 20.11, 1},
	} {
		if got := step(tc.tempC); got != tc.want {
			t.Errorf("%s: %d pushes, want %d", tc.what, got, tc.want)
		}
	}
}

// TestZoneMeasurePushMinuteMode: a zone with no setting, and a zone set to
// minute, push an unchanged measure every minute.
func TestZoneMeasurePushMinuteMode(t *testing.T) {
	for name, opts := range map[string]map[int]string{
		"default": nil,
		"minute":  {3: tado.MeasurePushMinute},
	} {
		t.Run(name, func(t *testing.T) {
			a := newInstallAPIOn(t, windowInstall(t, func(in *tado.Install) {
				in.Options.ZoneOwners = map[int]string{3: tado.ZoneOwnerCoordinator}
				in.Options.ZoneMeasurePushes = opts
			}))
			stored := loadStored(t, a)
			clock := newTestClock(windowStart)
			d, url := newWindowDaemon(t, stored, clock, a.store)
			var view map[string]any
			if code := postJSON(t, http.MethodPut, url+"/api/zones/3/schedule",
				allDayProgram(map[string]any{"minute": 0, "setpoint_c": 19.5}), &view); code != http.StatusOK {
				t.Fatalf("schedule: code=%d %v", code, view)
			}
			seedBlock(t, d, stored, earlyValve, 3)
			valve := wireOf(t, stored, earlyValve)
			for i := range 4 {
				if code := postJSON(t, http.MethodPost, url+"/api/zones/3/temperature", map[string]any{"tempC": 20.0}, &view); code != http.StatusOK {
					t.Fatalf("temperature: code=%d %v", code, view)
				}
				clock.advance(time.Minute)
				if _, err := d.do(func(e *tado.EmuState) (any, error) { d.tickZoneOwners(e); return nil, nil }); err != nil {
					t.Fatal(err)
				}
				if n := pending(t, d, valve); n != 1 {
					t.Fatalf("step %d: %d pushes, want 1", i, n)
				}
				takeMeasure(t, d, stored, valve)
			}
		})
	}
}

// TestZoneMeasurePushPatch: PATCH /api/install/zones/{n} takes measure_push on
// a heating zone, shows it in the zone view, refuses an unknown value and an
// unknown zone, and stores only the change mode.
func TestZoneMeasurePushPatch(t *testing.T) {
	a := newInstallAPIOn(t, windowInstall(t, nil))
	const zone = "/api/install/zones/3"
	view := func(res map[string]any) any {
		t.Helper()
		z, ok := res["zone"].(map[string]any)
		if !ok {
			t.Fatalf("answer %v carries no zone", res)
		}
		return z["measure_push"]
	}
	if got := view(a.get(zone)); got != "minute" {
		t.Errorf("default measure_push = %v, want minute", got)
	}
	if got := view(a.mutate(http.MethodPatch, zone, map[string]any{"measure_push": "change"})); got != "change" {
		t.Errorf("patch answer measure_push = %v, want change", got)
	}
	if got := view(a.get(zone)); got != "change" {
		t.Errorf("zone view measure_push = %v, want change", got)
	}
	if got := loadStored(t, a).Options.ZoneMeasurePush(3); got != tado.MeasurePushChange {
		t.Errorf("stored measure_push = %q, want change", got)
	}
	for _, tc := range []struct{ path, mode string }{
		{zone, "hourly"}, {zone, ""}, {"/api/install/zones/0", "change"},
	} {
		if code, res := a.call(http.MethodPatch, tc.path, map[string]any{"measure_push": tc.mode}); code != http.StatusBadRequest {
			t.Errorf("%s measure_push %q: code=%d %v, want 400", tc.path, tc.mode, code, res)
		}
	}
	if got := loadStored(t, a).Options.ZoneMeasurePush(3); got != tado.MeasurePushChange {
		t.Errorf("stored measure_push after a refused patch = %q, want change", got)
	}
	a.mutate(http.MethodPatch, zone, map[string]any{"measure_push": "minute"})
	if got := loadStored(t, a).Options.ZoneMeasurePushes; len(got) != 0 {
		t.Errorf("stored measure_push = %v, want none: minute is the default", got)
	}
}

// TestZoneDeleteDropsItsOwnerAndPushMode: a zone that is deleted leaves no
// owner and no push mode behind. A key for a zone that is no longer declared
// fails the validation of the installation, so the delete itself was refused.
func TestZoneDeleteDropsItsOwnerAndPushMode(t *testing.T) {
	a := newInstallAPI(t)
	a.mutate(http.MethodPost, "/api/install/zones", map[string]any{"number": 3, "kind": "heating"})
	a.mutate(http.MethodPatch, "/api/install/zones/3", map[string]any{"owner": "coordinator", "measure_push": "change"})
	a.mutate(http.MethodDelete, "/api/install/zones/3", nil)
	stored := loadStored(t, a)
	if len(stored.Options.ZoneOwners) != 0 || len(stored.Options.ZoneMeasurePushes) != 0 {
		t.Errorf("after the delete: owners %v, push modes %v, want none", stored.Options.ZoneOwners, stored.Options.ZoneMeasurePushes)
	}
}
