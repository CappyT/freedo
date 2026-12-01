package tado

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// timerReturnEmu returns an engine whose clock the test moves through *now.
func timerReturnEmu(t *testing.T, now *time.Time) (*EmuState, *bytes.Buffer) {
	t.Helper()
	cfg := fixtureInstall(t).EmuConfig()
	cfg.Now = func() time.Time { return *now }
	var logged bytes.Buffer
	return NewEmu(cfg, NewUnhandledLogger(&logged)), &logged
}

// expireReturn moves the clock by after and checks that the timer of zone 10
// on the bedroom valve queued its return write.
func expireReturn(t *testing.T, e *EmuState, now *time.Time, after time.Duration) {
	t.Helper()
	*now = now.Add(after)
	due, err := e.ExpireBoosts(*now)
	if err != nil || len(due) != 1 {
		t.Fatalf("expiry due=%v err=%v, want one write", due, err)
	}
}

func queuedKinds(e *EmuState, wire []byte) []string {
	var kinds []string
	for _, d := range e.queue[hexEUI(wire)] {
		kinds = append(kinds, d.kind)
	}
	return kinds
}

func wantKinds(t *testing.T, what string, e *EmuState, wire []byte, want ...string) {
	t.Helper()
	got := queuedKinds(e, wire)
	if len(got) != len(want) {
		t.Fatalf("%s: queue=%v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s: queue=%v, want %v", what, got, want)
		}
	}
}

// oneRefusal returns the single refusal e noted since the last call.
func oneRefusal(t *testing.T, e *EmuState) TimerRefusal {
	t.Helper()
	got := e.TakeTimerRefusals()
	if len(got) != 1 {
		t.Fatalf("%d refusals noted, want 1: %+v", len(got), got)
	}
	return got[0]
}

// TestTimerReturnRefusedClosesTheTimer: a 4.00 or 4.02 answer to the write that
// returns an elapsed timer closes the timer, so no tick queues the write again,
// and queues the d/config re-read that refreshes the zone table of the device.
func TestTimerReturnRefusedClosesTheTimer(t *testing.T) {
	for _, tc := range []struct{ code, cause string }{
		{"4.02", "zone id unknown to the device (stale zone table)"},
		{"4.00", "bad request"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
			e, logged := timerReturnEmu(t, &now)
			if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
				t.Fatal(err)
			}
			wire := mustHex(bedroomEUIHex)
			answerQueued(t, e, wire, "2.04")
			expireReturn(t, e, &now, BoostDuration)
			e.TakeDeliveredChanged()

			answerQueued(t, e, wire, tc.code)

			if n := len(e.ExportDesiredState().Boost); n != 0 {
				t.Fatalf("%d timers stored after %s, want none", n, tc.code)
			}
			if !e.TakeDeliveredChanged() {
				t.Error("closing the timer did not mark the desired state for saving")
			}
			for i := 0; i < 5; i++ {
				now = now.Add(2 * time.Second)
				if due, err := e.ExpireBoosts(now); err != nil || len(due) != 0 {
					t.Fatalf("tick %d queued a write: due=%v err=%v", i, due, err)
				}
			}
			wantKinds(t, "after the refusal", e, wire, configRereadKind)
			line := oneRefusal(t, e).String()
			for _, want := range []string{"zone 10", "answered " + tc.code, "boost write", tc.cause, "timer closed", "config re-read queued"} {
				if !strings.Contains(line, want) {
					t.Errorf("warning %q lacks %q", line, want)
				}
			}
			if tc.code == "4.00" && strings.Contains(line, "stale") {
				t.Errorf("warning %q names a stale table for a 4.00", line)
			}
			if logged.Len() != 0 {
				t.Errorf("the unhandled log took %q", logged.String())
			}
		})
	}
}

// TestTimerReturnRefusedClosesTheDHWTimer: the hot-water return takes the same
// hook as a room return.
func TestTimerReturnRefusedClosesTheDHWTimer(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	if err := e.EnqueueDHWOverlay("RU1000000001", 0, 50, true, time.Hour, ""); err != nil {
		t.Fatal(err)
	}
	wire, _, err := e.resolve("RU1000000001")
	if err != nil {
		t.Fatal(err)
	}
	answerQueued(t, e, wire, "2.04")
	now = now.Add(time.Hour)
	if due, err := e.ExpireBoosts(now); err != nil || len(due) != 1 {
		t.Fatalf("expiry due=%v err=%v", due, err)
	}
	answerQueued(t, e, wire, "4.02")
	if n := len(e.ExportDesiredState().Boost); n != 0 {
		t.Fatalf("%d timers stored after 4.02, want none", n)
	}
	if due, err := e.ExpireBoosts(now.Add(time.Minute)); err != nil || len(due) != 0 {
		t.Fatalf("tick after the refusal: due=%v err=%v", due, err)
	}
	if r := oneRefusal(t, e); r.Kind != "dhw" || r.Zone != 0 {
		t.Errorf("refusal %+v, want the hot-water write of zone 0", r)
	}
}

// TestTimerReturnRefusedStaysClosedAfterRestart: the closed timer is gone from
// the stored state, so a restart queues no write.
func TestTimerReturnRefusedStaysClosedAfterRestart(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	wire := mustHex(bedroomEUIHex)
	answerQueued(t, e, wire, "2.04")
	expireReturn(t, e, &now, BoostDuration)
	if n := len(e.ExportDesiredState().Boost); n != 1 {
		t.Fatalf("%d timers stored before the answer, want 1", n)
	}
	answerQueued(t, e, wire, "4.02")

	restarted, _ := timerReturnEmu(t, &now)
	if err := restarted.RestoreDesiredState(e.ExportDesiredState()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		now = now.Add(2 * time.Second)
		if due, err := restarted.ExpireBoosts(now); err != nil || len(due) != 0 {
			t.Fatalf("restart tick %d queued a write: due=%v err=%v", i, due, err)
		}
	}
	wantKinds(t, "after the restart", restarted, wire)
}

// TestTimerReturnBusyKeepsRetrying: a 5.03 is no proof of a stale table, so the
// timer stays and the write retries.
func TestTimerReturnBusyKeepsRetrying(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	wire := mustHex(bedroomEUIHex)
	answerQueued(t, e, wire, "2.04")
	expireReturn(t, e, &now, BoostDuration)

	answerQueued(t, e, wire, "5.03")

	if n := len(e.ExportDesiredState().Boost); n != 1 {
		t.Fatalf("%d timers stored after 5.03, want 1", n)
	}
	wantKinds(t, "after the 5.03", e, wire, "boost")
	if got := e.TakeTimerRefusals(); len(got) != 0 {
		t.Errorf("5.03 noted %+v", got)
	}
}

// TestTimerRefusedRereadsOncePerHour: a device that keeps refusing gets the
// re-read trigger once per hour, but each refusal still closes its timer.
func TestTimerRefusedRereadsOncePerHour(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	wire := mustHex(bedroomEUIHex)
	answerQueued(t, e, wire, "2.04")
	expireReturn(t, e, &now, BoostDuration)
	answerQueued(t, e, wire, "4.02")
	wantKinds(t, "first refusal", e, wire, configRereadKind)
	oneRefusal(t, e)
	answerQueued(t, e, wire, "2.04")

	refuse := func(after time.Duration) {
		t.Helper()
		if err := e.SetZoneOverlayTimer(10, []string{"bedroom"}, after, ""); err != nil {
			t.Fatal(err)
		}
		expireReturn(t, e, &now, after)
		answerQueued(t, e, wire, "4.02")
		if n := len(e.ExportDesiredState().Boost); n != 0 {
			t.Fatalf("%d timers stored after the refusal, want none", n)
		}
	}
	refuse(10 * time.Minute)
	wantKinds(t, "second refusal within the hour", e, wire)
	if line := oneRefusal(t, e).String(); !strings.Contains(line, "timer closed") || !strings.Contains(line, "not queued") {
		t.Errorf("warning %q does not say that the timer closed and no re-read went out", line)
	}

	refuse(time.Hour)
	wantKinds(t, "refusal an hour later", e, wire, configRereadKind)
}

// TestTimerRefusedCountsAForeignReread: a re-read that another path queued
// still starts the hour, so the next refusal queues no second one.
func TestTimerRefusedCountsAForeignReread(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	wire := mustHex(bedroomEUIHex)
	refuse := func(foreign bool) {
		t.Helper()
		if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
			t.Fatal(err)
		}
		if foreign {
			if err := e.queueConfigReread(bedroomEUIHex); err != nil {
				t.Fatal(err)
			}
		}
		answerQueued(t, e, wire, "4.02")
	}
	refuse(true)
	if line := oneRefusal(t, e).String(); !strings.Contains(line, "already queued") {
		t.Errorf("warning %q does not say that a re-read waited", line)
	}
	answerQueued(t, e, wire, "2.04")
	now = now.Add(time.Minute)
	refuse(false)
	wantKinds(t, "refusal after the foreign re-read", e, wire)
}

// TestTimerStartRefusedClosesTheTimer: a 4.00 or 4.02 answer to the write that
// opens an overlay closes the timer that write armed. The zone cache takes a
// block only when the node takes the write, so the zone stays as the node
// holds it.
func TestTimerStartRefusedClosesTheTimer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(e *EmuState) error
		kind  string
	}{
		{"boost", func(e *EmuState) error { return e.EnqueueBoost("bedroom", 10, true) }, "boost"},
		{"timed setpoint", func(e *EmuState) error {
			return e.EnqueueSetpoint("bedroom", SetpointParams{ID: 10, Setpoint: 22, Overlay: 3, Duration: time.Hour})
		}, "setpoint"},
		{"until auto change", func(e *EmuState) error {
			return e.EnqueueSetpoint("bedroom", SetpointParams{ID: 10, Setpoint: 22, Overlay: 1, EndRule: OverlayEndUntilAutoChange})
		}, "setpoint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
			e, _ := timerReturnEmu(t, &now)
			wire := mustHex(bedroomEUIHex)
			blockBefore, knownBefore := e.ZoneBlock(10)
			if err := tc.start(e); err != nil {
				t.Fatal(err)
			}
			if _, ok := e.ZoneOverlayTimer(10); !ok {
				t.Fatal("the write armed no timer")
			}
			e.TakeDeliveredChanged()

			answerQueued(t, e, wire, "4.02")

			if timer, ok := e.ZoneOverlayTimer(10); ok || len(e.ExportDesiredState().Boost) != 0 {
				t.Fatalf("the refused start left the timer %+v", timer)
			}
			if !e.TakeDeliveredChanged() {
				t.Error("closing the timer did not mark the desired state for saving")
			}
			if block, known := e.ZoneBlock(10); known != knownBefore || block.Overlay != blockBefore.Overlay {
				t.Errorf("zone block %+v known=%t, want what the node held: %+v known=%t", block, known, blockBefore, knownBefore)
			}
			wantKinds(t, "after the refusal", e, wire, configRereadKind)
			r := oneRefusal(t, e)
			if r.Kind != tc.kind || r.Zone != 10 || r.Code != "4.02" || !strings.Contains(r.String(), tc.kind+" write") {
				t.Errorf("refusal %+v: %s", r, r.String())
			}
		})
	}
}

// TestTimerStartRefusedKeepsANewerTimer: the refused write closes the timer it
// armed and no other. A newer write armed one after it.
func TestTimerStartRefusedKeepsANewerTimer(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, _ := timerReturnEmu(t, &now)
	wire := mustHex(bedroomEUIHex)
	if err := e.EnqueueSetpoint("bedroom", SetpointParams{ID: 10, Setpoint: 22, Overlay: 3, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.NextQueuedDownlink("bedroom"); err != nil || !ok {
		t.Fatalf("first write not on the air: ok=%t err=%v", ok, err)
	}
	if err := e.EnqueueSetpoint("bedroom", SetpointParams{ID: 10, Setpoint: 23, Overlay: 3, Duration: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}

	answerQueued(t, e, wire, "4.02")

	timer, ok := e.ZoneOverlayTimer(10)
	if !ok || !timer.ExpiresAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("timer %+v ok=%t, want the one the newer write armed", timer, ok)
	}
	if got := e.TakeTimerRefusals(); len(got) != 0 {
		t.Errorf("noted %+v for a write whose timer was replaced", got)
	}
}

// TestRefusedWriteWithNoTimerQueuesNoReread: a write that arms no timer and
// ends none takes the ordinary 4.xx drop and nothing else.
func TestRefusedWriteWithNoTimerQueuesNoReread(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerReturnEmu(t, &now)
	wire := mustHex(bedroomEUIHex)
	if err := e.EnqueueSetpoint("bedroom", SetpointParams{ID: 10, Setpoint: 22, Overlay: 2}); err != nil {
		t.Fatal(err)
	}
	answerQueued(t, e, wire, "4.02")
	wantKinds(t, "after the refusal", e, wire)
	if got := e.TakeTimerRefusals(); len(got) != 0 || logged.Len() != 0 {
		t.Fatalf("refusals=%+v log=%q, want neither", got, logged.String())
	}
}
