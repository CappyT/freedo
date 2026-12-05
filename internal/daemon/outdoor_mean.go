package daemon

// outdoor_mean: the default weather curve follows the mean outdoor temperature
// of the last 24 hours. Its fit is on monthly means, and the daily swing of the
// current reading moved the served limit twice a day. Each change makes the wall
// thermostat reload its config and register its zones again, and it reports the
// zones it did not register yet in frost for some seconds.

import (
	"context"
	"log"
	"math"
	"time"

	"freedo/tado"
)

const outdoorMeanWindow = 24 * time.Hour

// outdoorHour sums the outdoor samples of the hour that starts at AtMs: one
// sample for each historyEvery slot while the reading is fresh.
type outdoorHour struct {
	AtMs int64   `json:"atMs"`
	Sum  float64 `json:"sum"`
	N    int     `json:"n"`
}

// inWindow says whether the hour ends inside the last 24 hours and does not
// start after now. A later hour is left from a clock that stepped back.
func (h outdoorHour) inWindow(now time.Time) bool {
	start := time.UnixMilli(h.AtMs)
	return !start.After(now) && start.Add(time.Hour).After(now.Add(-outdoorMeanWindow))
}

// sampleOutdoor adds the fresh reading once for each historyEvery slot, drops
// the hours that left the window and stores the window, so that a restart keeps
// the mean. A slot before the last one comes from a clock that stepped back, and
// takes a sample too.
func (d *daemon) sampleOutdoor(o tado.Options, now time.Time) {
	c := d.freshOutdoor(o, now)
	slot := now.Truncate(historyEvery)
	if c == nil || slot.Equal(d.outdoorSlot) {
		return
	}
	d.outdoorSlot = slot
	kept := d.outdoorHours[:0]
	for _, h := range d.outdoorHours {
		if h.inWindow(now) {
			kept = append(kept, h)
		}
	}
	hour := now.Truncate(time.Hour).UnixMilli()
	if n := len(kept); n > 0 && kept[n-1].AtMs == hour {
		kept[n-1].Sum += *c
		kept[n-1].N++
	} else {
		kept = append(kept, outdoorHour{AtMs: hour, Sum: *c, N: 1})
	}
	d.outdoorHours = kept
	if d.state == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyWriteBudget)
	defer cancel()
	if err := d.state.SetOutdoorHours(ctx, kept); err != nil {
		log.Printf("persist the outdoor mean: %v", err)
	}
}

// outdoorMean is the mean of the samples of the last 24 hours, nil without one.
func (d *daemon) outdoorMean(now time.Time) *float64 {
	sum, n := 0.0, 0
	for _, h := range d.outdoorHours {
		if h.inWindow(now) {
			sum, n = sum+h.Sum, n+h.N
		}
	}
	if n == 0 {
		return nil
	}
	mean := sum / float64(n)
	return &mean
}

// defaultCurveOutdoor is the outdoor temperature of the default curve: the
// 24 hour mean while the current reading is fresh, nil while it is missing or
// stale, as for a curve of the user.
func (d *daemon) defaultCurveOutdoor(o tado.Options, now time.Time) *float64 {
	fresh := d.freshOutdoor(o, now)
	if fresh == nil {
		return nil
	}
	if mean := d.outdoorMean(now); mean != nil {
		return mean
	}
	return fresh
}

// restoreOutdoorHours loads the stored window before the engine starts. The
// window fills again in 24 hours, so a value it cannot read only starts it
// empty.
func (d *daemon) restoreOutdoorHours() {
	if d.state == nil {
		return
	}
	stored, err := d.state.OutdoorHours(context.Background())
	if err != nil {
		log.Printf("WARNING: the outdoor mean starts empty: %v", err)
		return
	}
	for _, h := range stored {
		if h.N > 0 && math.Abs(h.Sum/float64(h.N)) <= outdoorBoundC {
			d.outdoorHours = append(d.outdoorHours, h)
		}
	}
}
