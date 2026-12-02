package tado

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
)

const ruEUIHex = "05a2cafa07c51b00" // RU1000000001, zones 0 and 1

// movedBedroomInstall moves the bedroom valve from zone 10 to zone 2. Zone 10
// stays declared, with the study valve as its only member.
func movedBedroomInstall(t *testing.T) *Install {
	t.Helper()
	return variantInstall(t,
		[2]string{officeDevice, officeDevice + studyDevice},
		[2]string{zone2, strings.Replace(zone2, "members: [VA1000000007]", "members: [VA1000000007, VA1000000005]", 1)},
		[2]string{zone10, strings.ReplaceAll(zone10, "VA1000000005", "VA9000000001")},
	)
}

// timerEmu returns an engine of in on the clock *now, and its unhandled log.
func timerEmu(in *Install, now *time.Time) (*EmuState, *bytes.Buffer) {
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return *now }
	var logged bytes.Buffer
	return NewEmu(cfg, NewUnhandledLogger(&logged)), &logged
}

// wantTimerDropped checks that zone holds no timer, in memory and in the state
// to save, that the save is owed and that the log names the drop once.
func wantTimerDropped(t *testing.T, e *EmuState, logged *bytes.Buffer, zone int, reason string) {
	t.Helper()
	if timer, ok := e.ZoneOverlayTimer(zone); ok {
		t.Errorf("zone %d keeps the timer %+v", zone, timer)
	}
	if stored := e.ExportDesiredState().Boost; len(stored) != 0 {
		t.Errorf("the state to save keeps %v", stored)
	}
	if !e.TakeDeliveredChanged() {
		t.Error("the drop did not mark the desired state for saving")
	}
	if n := strings.Count(logged.String(), reason); n != 1 {
		t.Errorf("%d log lines with %q, want 1: %q", n, reason, logged.String())
	}
}

// wantNoReturn moves the clock past every deadline and checks that no tick
// queues a write to wire.
func wantNoReturn(t *testing.T, e *EmuState, now *time.Time, wire string) {
	t.Helper()
	*now = now.Add(BoostDuration + time.Hour)
	for i := 0; i < 3; i++ {
		if due, err := e.ExpireBoosts(*now); err != nil || slices.Contains(due, wire) {
			t.Fatalf("tick %d: due=%v err=%v, want no write to %s", i, due, err, wire)
		}
		*now = now.Add(2 * time.Second)
	}
	if kinds := queuedKinds(e, mustHex(wire)); slices.Contains(kinds, "boost") || slices.Contains(kinds, "dhw") {
		t.Fatalf("queue of %s = %v, want no return write", wire, kinds)
	}
}

// boostedBedroomState returns the stored state of a boost that the bedroom
// valve took in zone 10.
func boostedBedroomState(t *testing.T, now *time.Time) DesiredState {
	t.Helper()
	e, _ := timerEmu(fixtureInstall(t), now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	answerQueued(t, e, mustHex(bedroomEUIHex), "2.04")
	state := e.ExportDesiredState()
	if len(state.Boost) != 1 {
		t.Fatalf("stored timers = %v, want one", state.Boost)
	}
	return state
}

// TestRestoreDropsTimerOfFormerMember: a stored timer of zone 10 on a valve that
// the installation now declares in zone 2 does not come back. The valve answers
// 4.02 to a write for a zone that it left, so the return is never sent.
func TestRestoreDropsTimerOfFormerMember(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	state := boostedBedroomState(t, &now)

	e, logged := timerEmu(movedBedroomInstall(t), &now)
	if err := e.RestoreDesiredState(state); err != nil {
		t.Fatal(err)
	}
	wantTimerDropped(t, e, logged, 10, rsnTimerDropped+"=10")
	wantNoReturn(t, e, &now, bedroomEUIHex)
	if got := e.TakeTimerRefusals(); len(got) != 0 {
		t.Errorf("refusals noted: %+v", got)
	}
	if n := strings.Count(logged.String(), rsnTimerDropped); n != 1 {
		t.Errorf("%d drop lines after the deadline, want 1: %q", n, logged.String())
	}
}

// TestRestoreKeepsTimerOfMember: the timer of a declared member comes back and
// queues its return.
func TestRestoreKeepsTimerOfMember(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	state := boostedBedroomState(t, &now)

	e, logged := timerEmu(fixtureInstall(t), &now)
	if err := e.RestoreDesiredState(state); err != nil {
		t.Fatal(err)
	}
	wantZoneTimer(t, e, "restored", 10, bedroomEUIHex, now.Add(BoostDuration))
	now = now.Add(BoostDuration)
	if due, err := e.ExpireBoosts(now); err != nil || !slices.Equal(due, []string{bedroomEUIHex}) {
		t.Fatalf("expiry due=%v err=%v, want %s", due, err, bedroomEUIHex)
	}
	wantKinds(t, "after the deadline", e, mustHex(bedroomEUIHex), "boost")
	if logged.Len() != 0 {
		t.Errorf("the unhandled log took %q", logged.String())
	}
}

// TestTimersOfDeviceInTwoZones: the wall thermostat is the heat source, a
// member of the hot-water zone 0 and of the room zone 1. It keeps the timer of
// each across a restore and a reload, and each one queues its own return.
func TestTimersOfDeviceInTwoZones(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	first, _ := timerEmu(fixtureInstall(t), &now)
	if err := first.EnqueueDHWOverlay(ruEUIHex, 0, 50, true, time.Hour, ""); err != nil {
		t.Fatal(err)
	}
	if err := first.EnqueueSetpoint(ruEUIHex, SetpointParams{ID: 1, Setpoint: 21, Sched: 20, Overlay: 3, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	takeRestores(t, first, ruEUIHex)

	e, logged := timerEmu(fixtureInstall(t), &now)
	if err := e.RestoreDesiredState(first.ExportDesiredState()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SetInstall(movedBedroomInstall(t)); err != nil {
		t.Fatal(err)
	}
	wantZoneTimer(t, e, "hot water", 0, ruEUIHex, now.Add(time.Hour))
	wantZoneTimer(t, e, "room", 1, ruEUIHex, now.Add(time.Hour))
	delete(e.queue, ruEUIHex)
	now = now.Add(time.Hour)
	if due, err := e.ExpireBoosts(now); err != nil || !slices.Equal(due, []string{ruEUIHex}) {
		t.Fatalf("expiry due=%v err=%v, want %s", due, err, ruEUIHex)
	}
	if got := takeRestores(t, e, ruEUIHex); !slices.Equal(got, []string{"dhw id=0", "boost id=1"}) {
		t.Errorf("returns = %v, want the hot-water and the room return", got)
	}
	if strings.Contains(logged.String(), rsnTimerDropped) {
		t.Errorf("the unhandled log took %q", logged.String())
	}
}

// TestReloadDropsTimerOfFormerMember: an installation change reaches the engine
// through SetInstall, with no restore. It drops the timer of a member that
// left its zone, and the timers of a zone that left the installation.
func TestReloadDropsTimerOfFormerMember(t *testing.T) {
	for _, tc := range []struct {
		name string
		next func(*testing.T) *Install
	}{
		{"member moved", movedBedroomInstall},
		{"zone deleted", func(t *testing.T) *Install { return variantInstall(t, [2]string{zone10, ""}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
			e, logged := timerEmu(fixtureInstall(t), &now)
			if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
				t.Fatal(err)
			}
			if err := e.EnqueueBoost("bath", 2, true); err != nil {
				t.Fatal(err)
			}
			answerQueued(t, e, mustHex(bedroomEUIHex), "2.04")
			answerQueued(t, e, mustHex(bathEUIHex), "2.04")
			e.TakeDeliveredChanged()

			if _, _, err := e.SetInstall(tc.next(t)); err != nil {
				t.Fatal(err)
			}
			if timer, ok := e.ZoneOverlayTimer(10); ok {
				t.Errorf("zone 10 keeps the timer %+v", timer)
			}
			wantZoneTimer(t, e, "the zone that kept its member", 2, bathEUIHex, now.Add(BoostDuration))
			if stored := e.ExportDesiredState().Boost; len(stored) != 1 {
				t.Errorf("the state to save holds %v, want the timer of zone 2 alone", stored)
			}
			if !e.TakeDeliveredChanged() {
				t.Error("the drop did not mark the desired state for saving")
			}
			if n := strings.Count(logged.String(), rsnTimerDropped+"=10"); n != 1 {
				t.Errorf("%d drop lines, want 1: %q", n, logged.String())
			}
			delete(e.queue, bedroomEUIHex)
			wantNoReturn(t, e, &now, bedroomEUIHex)
		})
	}
}

// TestReloadKeepsTimerOfQueuedWrite: the write that arms a timer still waits
// for the valve when a reload moves the valve out of the zone. The valve can
// take the write before it reads its new zone table, so the timer stays and its
// return goes out at the deadline.
func TestReloadKeepsTimerOfQueuedWrite(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerEmu(fixtureInstall(t), &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SetInstall(movedBedroomInstall(t)); err != nil {
		t.Fatal(err)
	}
	wantZoneTimer(t, e, "after the reload", 10, bedroomEUIHex, now.Add(BoostDuration))
	for e.Pending(bedroomEUIHex) > 0 {
		answerQueued(t, e, mustHex(bedroomEUIHex), "2.04")
	}
	now = now.Add(BoostDuration)
	if due, err := e.ExpireBoosts(now); err != nil || !slices.Equal(due, []string{bedroomEUIHex}) {
		t.Fatalf("expiry due=%v err=%v, want %s", due, err, bedroomEUIHex)
	}
	wantKinds(t, "after the deadline", e, mustHex(bedroomEUIHex), "boost")
	if strings.Contains(logged.String(), rsnTimerDropped) {
		t.Errorf("the unhandled log took %q", logged.String())
	}
}

// TestReloadDropsTimerOfDeletedZoneWithQueuedWrite: no return can be built for
// a zone that left the installation, so its timer goes at once, also while
// the write that armed it still waits for the valve.
func TestReloadDropsTimerOfDeletedZoneWithQueuedWrite(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	e, logged := timerEmu(fixtureInstall(t), &now)
	if err := e.EnqueueBoost("bedroom", 10, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SetInstall(variantInstall(t, [2]string{zone10, ""})); err != nil {
		t.Fatal(err)
	}
	wantTimerDropped(t, e, logged, 10, rsnTimerDropped+"=10")
	now = now.Add(BoostDuration + time.Hour)
	if due, err := e.ExpireBoosts(now); err != nil || len(due) != 0 {
		t.Fatalf("expiry due=%v err=%v, want no write and no error", due, err)
	}
}

// TestExpiryReturnsTimerOfNonMember: a timer of a node that the installation
// does not declare in the zone, and that passed the restore and the reload,
// still gets its return, because the node can run the overlay. A 2.04 ends the
// timer as for a member. A 4.02 says that the zone table of the node agrees
// with the installation: the timer is dropped with no refusal and no re-read.
func TestExpiryReturnsTimerOfNonMember(t *testing.T) {
	for _, code := range []string{"2.04", "4.02"} {
		t.Run(code, func(t *testing.T) {
			now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
			e, logged := timerEmu(movedBedroomInstall(t), &now)
			// The route of a node takes the id of any declared zone.
			if err := e.EnqueueBoost(bedroomEUIHex, 10, true); err != nil {
				t.Fatal(err)
			}
			wire := mustHex(bedroomEUIHex)
			answerQueued(t, e, wire, "2.04")
			wantZoneTimer(t, e, "before the deadline", 10, bedroomEUIHex, now.Add(BoostDuration))

			now = now.Add(BoostDuration)
			if due, err := e.ExpireBoosts(now); err != nil || !slices.Equal(due, []string{bedroomEUIHex}) {
				t.Fatalf("expiry due=%v err=%v, want %s", due, err, bedroomEUIHex)
			}
			wantKinds(t, "after the deadline", e, wire, "boost")
			if logged.Len() != 0 {
				t.Fatalf("the unhandled log took %q before the answer", logged.String())
			}
			e.TakeDeliveredChanged()

			answerQueued(t, e, wire, code)
			if got := e.TakeTimerRefusals(); len(got) != 0 {
				t.Errorf("refusals noted: %+v", got)
			}
			if e.Pending(bedroomEUIHex) != 0 {
				t.Errorf("queue = %v, want no re-read and no second return", queuedKinds(e, wire))
			}
			if code == "4.02" {
				wantTimerDropped(t, e, logged, 10, rsnTimerDropped+"=10")
			} else if _, ok := e.ZoneOverlayTimer(10); ok || logged.Len() != 0 {
				t.Errorf("timer kept=%v, log %q: want the timer ended with no log line", ok, logged.String())
			}
			wantNoReturn(t, e, &now, bedroomEUIHex)
		})
	}
}
