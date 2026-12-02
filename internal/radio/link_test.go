package radio

import (
	"testing"
	"time"

	"freedo/cc1101"
	"freedo/tado"
)

// The radio counts each CSL job that reached the air against the device it
// addressed, with the MAC ACK of that job. A job that sent nothing and a
// broadcast count for nothing.
func TestRadioCountsLinkByDevice(t *testing.T) {
	rig := newPaceRig(t)
	rig.radio.airtimeLimit = false
	send := func(actions ...tado.Action) {
		t.Helper()
		if _, err := rig.radio.sendActions(actions); err != nil {
			t.Fatal(err)
		}
		rig.now = rig.now.Add(liveCSLBootstrapGlobalCooldown)
	}
	send(paceAction(1, tado.OriginRefresh))
	rig.finishAcked(22)
	send(paceAction(1, tado.OriginRefresh))
	rig.finish(22)
	send(paceAction(2, tado.OriginRefresh))
	rig.finish(0)
	broadcast := paceAction(0xff, tado.OriginRefresh)
	broadcast.Bytes[4] = 0xff
	send(broadcast)
	rig.finishAcked(22)
	// A fragmented attempt of three jobs has three csl tx lines.
	send(fragmentBlock(3, 0x0b01, 3)...)
	rig.finishAs(false, 22, 1, 1)

	got := rig.radio.LinkCounts()
	if len(got) != 2 || got["0401"] != (LinkCount{Tx: 2, Acked: 1}) || got["0403"] != (LinkCount{Tx: 3}) {
		t.Fatalf("link counts = %+v, want 2 jobs with 1 ACK for 0401 and 3 jobs for 0403", got)
	}
}

// A job that the radio sends at once with no queue counts too.
func TestRadioCountsLinkOfADirectJob(t *testing.T) {
	now := time.Unix(1000, 0)
	bridge := &orderedLiveBridge{cslResult: &cc1101.CSLTxResult{Sent: 22, Ack: &cc1101.RxFrame{}}}
	radio := &Live{br: bridge, clock: func() time.Time { return now }}
	if _, err := radio.sendActions([]tado.Action{paceAction(1, tado.OriginRefresh)}); err != nil {
		t.Fatal(err)
	}
	if got := radio.LinkCounts(); len(got) != 1 || got["0401"] != (LinkCount{Tx: 1, Acked: 1}) {
		t.Fatalf("link counts = %+v, want one acked job for 0401", got)
	}
}

// The counts cover the last hour in buckets of one minute: a job leaves the
// count when its minute is an hour old, and a device with no job left is gone.
func TestLinkCountsSlideOverOneHour(t *testing.T) {
	start := time.Unix(60000, 0)
	var c linkCounters
	sent := &cc1101.CSLTxResult{Sent: 22}
	acked := &cc1101.CSLTxResult{Sent: 22, Ack: &cc1101.RxFrame{}}
	c.countLink(paceFrame(1), acked, start)
	c.countLink(paceFrame(1), sent, start.Add(59*time.Second))
	c.countLink(paceFrame(1), sent, start.Add(30*time.Minute))
	c.countLink(paceFrame(2), acked, start)
	if n := len(c.links["0401"]); n != 2 {
		t.Fatalf("%d buckets for jobs in 2 different minutes, want 2", n)
	}
	for _, tc := range []struct {
		after time.Duration
		want  LinkCount
		known int
	}{
		{30 * time.Minute, LinkCount{Tx: 3, Acked: 1}, 2},
		{LinkWindow - time.Second, LinkCount{Tx: 3, Acked: 1}, 2},
		{LinkWindow, LinkCount{Tx: 1}, 1},
		{LinkWindow + 30*time.Minute, LinkCount{}, 0},
	} {
		got := c.linkCounts(start.Add(tc.after))
		if got["0401"] != tc.want || len(got) != tc.known || len(c.links) != tc.known {
			t.Errorf("after %v: counts %+v with %d devices kept, want %+v for 0401 and %d devices", tc.after, got, len(c.links), tc.want, tc.known)
		}
	}

	// A device with a job in every minute keeps one bucket for each minute of the hour.
	for i := 0; i < 3*60; i++ {
		c.countLink(paceFrame(3), sent, start.Add(time.Duration(i)*time.Minute))
	}
	if n := len(c.links["0403"]); n != int(LinkWindow/time.Minute) {
		t.Errorf("%d buckets after 3 hours of jobs, want %d", n, int(LinkWindow/time.Minute))
	}
}

// A clock that steps back leaves a bucket with a later minute. Its age is
// unknown, so the counts start again and no job outlives the window.
func TestLinkCountsRestartWhenTheClockStepsBack(t *testing.T) {
	start := time.Unix(60000, 0)
	var c linkCounters
	sent := &cc1101.CSLTxResult{Sent: 22}
	c.countLink(paceFrame(1), sent, start)
	back := start.Add(-5 * time.Minute)
	c.countLink(paceFrame(1), sent, back)
	if got := c.linkCounts(back)["0401"]; got != (LinkCount{Tx: 1}) {
		t.Errorf("counts after the step back = %+v, want the one job after it", got)
	}
	if got := c.linkCounts(back.Add(LinkWindow + time.Minute)); len(got) != 0 {
		t.Errorf("counts 61 minutes after the last job = %+v, want none", got)
	}
}
