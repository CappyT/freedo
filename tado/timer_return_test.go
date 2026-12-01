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

// TestTimerReturnRefusedClosesTheTimer: a 4.00 or 4.02 answer to the write that
// returns an elapsed timer closes the timer, so no tick queues the write again,
// and queues the d/config re-read that refreshes the zone table of the device.
func TestTimerReturnRefusedClosesTheTimer(t *testing.T) {
	for _, code := range []string{"4.02", "4.00"} {
		t.Run(code, func(t *testing.T) {
			now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
			e, logged := timerReturnEmu(t, &now)
			if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
				t.Fatal(err)
			}
			wire := mustHex(bedroomEUIHex)
			answerQueued(t, e, wire, "2.04")
			expireReturn(t, e, &now, BoostDuration)
			e.TakeDeliveredChanged()

			answerQueued(t, e, wire, code)

			if n := len(e.ExportDesiredState().Boost); n != 0 {
				t.Fatalf("%d timers stored after %s, want none", n, code)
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
			if kinds := queuedKinds(e, wire); len(kinds) != 1 || kinds[0] != configRereadKind {
				t.Fatalf("queue=%v, want one %s", kinds, configRereadKind)
			}
			line := logged.String()
			for _, want := range []string{"zone 10", "answered " + code, "timer closed", "config re-read queued"} {
				if !strings.Contains(line, want) {
					t.Errorf("log %q lacks %q", line, want)
				}
			}
			if n := strings.Count(line, "answered "+code); n != 1 {
				t.Errorf("%d warnings, want 1", n)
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
	if kinds := queuedKinds(restarted, wire); len(kinds) != 0 {
		t.Fatalf("restart queue=%v, want empty", kinds)
	}
}

// TestTimerReturnBusyKeepsRetrying: a 5.03 is no proof of a stale table, so the
// timer stays and the write retries.
func TestTimerReturnBusyKeepsRetrying(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerReturnEmu(t, &now)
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
	if kinds := queuedKinds(e, wire); len(kinds) != 1 || kinds[0] != "boost" {
		t.Fatalf("queue=%v, want the write to retry", kinds)
	}
	if logged.Len() != 0 {
		t.Errorf("5.03 logged %q", logged.String())
	}
}

// TestTimerReturnRefusedRereadsOncePerHour: a device that keeps refusing gets
// the re-read trigger once per hour, but each refusal still closes its timer.
func TestTimerReturnRefusedRereadsOncePerHour(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerReturnEmu(t, &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	wire := mustHex(bedroomEUIHex)
	answerQueued(t, e, wire, "2.04")
	expireReturn(t, e, &now, BoostDuration)
	answerQueued(t, e, wire, "4.02")
	if kinds := queuedKinds(e, wire); len(kinds) != 1 || kinds[0] != configRereadKind {
		t.Fatalf("first refusal queue=%v, want one %s", kinds, configRereadKind)
	}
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
	if kinds := queuedKinds(e, wire); len(kinds) != 0 {
		t.Fatalf("second refusal within the hour queued %v", kinds)
	}
	if n := strings.Count(logged.String(), "answered 4.02"); n != 2 {
		t.Errorf("%d warnings, want one per refusal", n)
	}

	refuse(time.Hour)
	if kinds := queuedKinds(e, wire); len(kinds) != 1 || kinds[0] != configRereadKind {
		t.Fatalf("refusal an hour later queue=%v, want one %s", kinds, configRereadKind)
	}
}

// TestRefusedBoostStartQueuesNoReread: a write that is not a timer return takes
// the ordinary 4.xx drop and nothing else.
func TestRefusedBoostStartQueuesNoReread(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerReturnEmu(t, &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	wire := mustHex(bedroomEUIHex)
	answerQueued(t, e, wire, "4.02")
	if kinds := queuedKinds(e, wire); len(kinds) != 0 || logged.Len() != 0 {
		t.Fatalf("queue=%v log=%q, want neither", kinds, logged.String())
	}
}
