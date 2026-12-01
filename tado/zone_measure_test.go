package tado

import (
	"io"
	"strings"
	"testing"
	"time"
)

// measureRig is an emulator whose zone 4 the coordinator owns, with one
// member, VA0000000001.
type measureRig struct {
	t    *testing.T
	in   *Install
	e    *EmuState
	now  *time.Time
	wire []byte
	key  string
}

func newMeasureRig(t *testing.T) *measureRig {
	t.Helper()
	in := synthInstall(t)
	in.Options.ZoneOwners = map[int]string{4: ZoneOwnerCoordinator}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return now }
	e := NewEmu(cfg, NewUnhandledLogger(io.Discard))
	va, err := in.Resolve("VA0000000001")
	if err != nil {
		t.Fatal(err)
	}
	return &measureRig{t: t, in: in, e: e, now: &now, wire: va.WireEUI(), key: hexEUI(va.WireEUI())}
}

// push queues a measure of zone 4 and puts its first attempt on the air.
func (r *measureRig) push(tempC float64) *queuedDownlink {
	r.t.Helper()
	if err := r.e.EnqueueZoneMeasure("VA0000000001", 4, tempC, 40, 500); err != nil {
		r.t.Fatal(err)
	}
	return r.attempt()
}

// attempt puts the next attempt of the head of the queue on the air.
func (r *measureRig) attempt() *queuedDownlink {
	r.t.Helper()
	if _, ok, err := r.e.NextQueuedDownlink(r.key); err != nil || !ok {
		r.t.Fatalf("no attempt ok=%t err=%v", ok, err)
	}
	return r.e.queue[r.key][0]
}

// TestSettleZoneMeasureAckedNoAnswer: a measure attempt that the member acked
// at MAC level and did not answer ends its round. The next round carries the
// new value, so a retry would cost airtime for an old one. The outcome has its
// own reason and its own counter. It is neither delivered nor dropped.
func TestSettleZoneMeasureAckedNoAnswer(t *testing.T) {
	r := newMeasureRig(t)
	d := r.push(18.25)
	if !r.e.SettleZoneMeasure(r.wire, d.mid, d.seq) {
		t.Fatal("an acked attempt with no answer did not end the round")
	}
	if n := r.e.Pending("VA0000000001"); n != 0 {
		t.Errorf("pending = %d, want 0: the round ended", n)
	}
	s := r.e.Stats()
	if s.ZoneMeasureUnanswered != 1 || s.DownlinksDropped != 0 || s.DownlinksDelivered != 0 {
		t.Errorf("unanswered=%d dropped=%d delivered=%d, want 1 0 0: the round counts in its own outcome only", s.ZoneMeasureUnanswered, s.DownlinksDropped, s.DownlinksDelivered)
	}
	h := r.e.history[r.key]
	if len(h) != 1 || h[0].Result != "dropped" || h[0].Reason != "acked-no-answer" || h[0].Tries != 1 {
		t.Errorf("history = %+v, want one dropped acked-no-answer after 1 try", h)
	}
}

// TestSettleZoneMeasureKeepsOtherWrites: only the attempt that the radio names
// ends. A write of another kind, an attempt under another MAC sequence and an
// idle queue are left alone.
func TestSettleZoneMeasureKeepsOtherWrites(t *testing.T) {
	r := newMeasureRig(t)
	d := r.push(18.25)
	if r.e.SettleZoneMeasure(r.wire, d.mid, d.seq+1) {
		t.Error("an attempt under another MAC sequence ended the round")
	}
	if r.e.SettleZoneMeasure(r.wire, d.mid+1, d.seq) {
		t.Error("an attempt under another MID ended the round")
	}
	if n := r.e.Pending("VA0000000001"); n != 1 {
		t.Fatalf("pending = %d, want the measure still queued", n)
	}
	r.e.queue[r.key][0].kind = "setpoint"
	if r.e.SettleZoneMeasure(r.wire, d.mid, d.seq) {
		t.Error("a write that is not a zone measure ended")
	}
	r.e.queue[r.key] = nil
	if r.e.SettleZoneMeasure(r.wire, d.mid, d.seq) {
		t.Error("an empty queue ended a round")
	}
}

// outcomes is the part of the counters that the delivery of a measure moves:
// delivered, dropped, unanswered and late.
func outcomes(s EmuStats) [4]int {
	return [4]int{s.DownlinksDelivered, s.DownlinksDropped, s.ZoneMeasureUnanswered, s.ZoneMeasureLate}
}

// answer feeds the ACK of dev for mid, under token, to the emulator.
func (r *measureRig) answer(dev string, mid uint16, token []byte, code string) {
	r.t.Helper()
	d, err := r.in.Resolve(dev)
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.OnFrame(synthZoneUplink(r.t, r.in, d.WireEUI(), CoAPReq{
		Type: "ACK", Code: code, MID: mid, Token: token,
		Options: []CoAPOption{optOctets}, Payload: TLV{Tag: "62a0", Val: []byte{0}}.Encode(),
	}))
}

// TestLateZoneMeasureAnswerIsDelivered: a member answers the 2.05 seconds or
// minutes late, under the MID of an attempt that ended. The measure counts as
// delivered, as the answer in the window does, whether the round ended on the
// ACK alone or on the retry limit.
func TestLateZoneMeasureAnswerIsDelivered(t *testing.T) {
	for name, end := range map[string]func(r *measureRig, d *queuedDownlink){
		"acked-no-answer": func(r *measureRig, d *queuedDownlink) { r.e.SettleZoneMeasure(r.wire, d.mid, d.seq) },
		"retry-limit": func(r *measureRig, d *queuedDownlink) {
			for range maxDownlinkTries - 1 {
				r.attempt()
			}
			if _, ok, _ := r.e.NextQueuedDownlink(r.key); ok {
				r.t.Fatal("an attempt went out past the retry limit")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeasureRig(t)
			d := r.push(18.25)
			mid := d.mid
			end(r, d)
			if n := r.e.Pending("VA0000000001"); n != 0 {
				t.Fatalf("pending = %d, want the round ended", n)
			}
			before := r.e.Stats()
			*r.now = r.now.Add(90 * time.Second)
			r.answer("VA0000000001", mid, []byte{}, "2.05")
			after := r.e.Stats()
			if after.DownlinksDelivered != before.DownlinksDelivered+1 || after.ZoneMeasureLate != 1 {
				t.Errorf("delivered %d -> %d, late = %d, want one more and 1", before.DownlinksDelivered, after.DownlinksDelivered, after.ZoneMeasureLate)
			}
			if after.DownlinksDropped != 0 {
				t.Errorf("dropped = %d after the late answer, want 0: the push counts once", after.DownlinksDropped)
			}
			if after.DownlinksDelivered+after.DownlinksDropped > after.DownlinksSent {
				t.Errorf("delivered %d + dropped %d > sent %d", after.DownlinksDelivered, after.DownlinksDropped, after.DownlinksSent)
			}
			if h := r.e.history[r.key][0]; h.Result != "delivered" || h.Reason != "late-answer" || h.MID != mid {
				t.Errorf("history = %+v, want delivered late-answer under %04x", h, mid)
			}
			r.answer("VA0000000001", mid, []byte{}, "2.05")
			if got := r.e.Stats(); outcomes(got) != outcomes(after) {
				t.Errorf("a second answer moved the counters: %v, want %v", outcomes(got), outcomes(after))
			}
		})
	}
}

// TestLateZoneMeasureAnswerIgnored: an answer counts only from the node that
// got the measure, as a 2.05 with an empty token, under a MID of the last 8
// measures within 5 minutes.
func TestLateZoneMeasureAnswerIgnored(t *testing.T) {
	r := newMeasureRig(t)
	d := r.push(18.25)
	mid := d.mid
	r.e.SettleZoneMeasure(r.wire, d.mid, d.seq)
	base := outcomes(r.e.Stats())
	check := func(what string) {
		t.Helper()
		if got := outcomes(r.e.Stats()); got != base {
			t.Errorf("%s moved the counters: %v, want %v", what, got, base)
		}
	}
	r.answer("RU0000000001", mid, []byte{}, "2.05")
	check("an answer from another node")
	r.answer("VA0000000001", mid, []byte{0x07}, "2.05")
	check("an answer with a token")
	r.answer("VA0000000001", mid, []byte{}, "5.03")
	check("a 5.03 answer")
	r.answer("VA0000000001", mid+1, []byte{}, "2.05")
	check("an answer under an unknown MID")
	*r.now = r.now.Add(5*time.Minute + time.Second)
	r.answer("VA0000000001", mid, []byte{}, "2.05")
	check("an answer after 5 minutes")
}

// TestLateZoneMeasureAnswerKeepsEightMeasures: the node keeps the MIDs of its
// last 8 measures.
func TestLateZoneMeasureAnswerKeepsEightMeasures(t *testing.T) {
	r := newMeasureRig(t)
	var mids []uint16
	for i := range 9 {
		d := r.push(18 + float64(i)/10)
		mids = append(mids, d.mid)
		r.e.SettleZoneMeasure(r.wire, d.mid, d.seq)
		*r.now = r.now.Add(10 * time.Second)
	}
	r.answer("VA0000000001", mids[0], []byte{}, "2.05")
	if got := r.e.Stats().ZoneMeasureLate; got != 0 {
		t.Errorf("late = %d after the oldest of 9 measures, want 0", got)
	}
	r.answer("VA0000000001", mids[1], []byte{}, "2.05")
	if got := r.e.Stats().ZoneMeasureLate; got != 1 {
		t.Errorf("late = %d after the oldest of the last 8, want 1", got)
	}
}

// TestLateZoneMeasureAnswerOfAReplacedPush: a late answer to a push that a newer
// one of the same zone replaced still counts as delivered for that push. A
// delivered measure updates no state, so nothing regresses. The newer push
// stays queued.
func TestLateZoneMeasureAnswerOfAReplacedPush(t *testing.T) {
	r := newMeasureRig(t)
	old := r.push(18.25)
	oldMID := old.mid
	r.e.SettleZoneMeasure(r.wire, old.mid, old.seq)
	if err := r.e.EnqueueZoneMeasure("VA0000000001", 4, 18.5, 40, 500); err != nil {
		t.Fatal(err)
	}
	before := r.e.Stats()
	histLen := len(r.e.history[r.key])
	r.answer("VA0000000001", oldMID, []byte{}, "2.05")
	after := r.e.Stats()
	if after.ZoneMeasureLate != before.ZoneMeasureLate+1 || after.DownlinksDelivered != before.DownlinksDelivered+1 {
		t.Errorf("late %d -> %d, delivered %d -> %d, want both +1",
			before.ZoneMeasureLate, after.ZoneMeasureLate, before.DownlinksDelivered, after.DownlinksDelivered)
	}
	if h := r.e.history[r.key]; len(h) != histLen+1 || h[0].Result != "delivered" || h[0].Reason != "late-answer" || h[0].MID != oldMID {
		t.Errorf("history = %+v, want one more row: delivered late-answer under %04x", h, oldMID)
	}
	if n := r.e.Pending("VA0000000001"); n != 1 {
		t.Errorf("pending = %d, want the newer measure still queued", n)
	}
}

// TestZoneMeasureCountersNeverExceedSent: delivered + dropped stays within sent
// whatever way a push ends: a late answer after a settle, after the retry
// limit and after a 5.03.
func TestZoneMeasureCountersNeverExceedSent(t *testing.T) {
	r := newMeasureRig(t)
	check := func(what string) {
		t.Helper()
		if s := r.e.Stats(); s.DownlinksDelivered+s.DownlinksDropped > s.DownlinksSent {
			t.Errorf("%s: delivered %d + dropped %d > sent %d", what, s.DownlinksDelivered, s.DownlinksDropped, s.DownlinksSent)
		}
	}
	a := r.push(18.25)
	r.e.SettleZoneMeasure(r.wire, a.mid, a.seq)
	check("settled")
	r.answer("VA0000000001", a.mid, []byte{}, "2.05")
	check("settled then late")
	b := r.push(18.5)
	answerQueued(t, r.e, r.wire, "5.03")
	check("busy")
	r.answer("VA0000000001", b.mid, []byte{}, "2.05")
	check("busy then late")
	c := r.push(18.75)
	for range maxDownlinkTries - 1 {
		r.attempt()
	}
	r.e.NextQueuedDownlink(r.key)
	check("retry limit")
	r.answer("VA0000000001", c.mid, []byte{}, "2.05")
	check("retry limit then late")
	if s := r.e.Stats(); s.DownlinksDelivered != 3 || s.DownlinksDropped != 0 {
		t.Errorf("delivered=%d dropped=%d, want 3 0: each push counts once", s.DownlinksDelivered, s.DownlinksDropped)
	}
}

// TestRemintedZoneMeasureIsTracked: a 5.xx other than 5.03 makes the daemon
// stamp the push with a new MID. A late 2.05 under the new MID counts. The
// answer under the old MID was the 5.xx, so a second answer under it does not.
func TestRemintedZoneMeasureIsTracked(t *testing.T) {
	r := newMeasureRig(t)
	a := r.push(18.25)
	old := a.mid
	r.answer("VA0000000001", old, []byte{}, "5.00")
	d := r.e.queue[r.key][0]
	if d.mid == old {
		t.Fatal("the 5.00 did not remint the MID")
	}
	mid := d.mid
	*r.now = r.now.Add(3 * time.Second)
	r.attempt()
	r.e.SettleZoneMeasure(r.wire, mid, d.seq)
	r.answer("VA0000000001", old, []byte{}, "2.05")
	if got := r.e.Stats().ZoneMeasureLate; got != 0 {
		t.Errorf("late = %d after an answer under the old MID, want 0", got)
	}
	r.answer("VA0000000001", mid, []byte{}, "2.05")
	if s := r.e.Stats(); s.ZoneMeasureLate != 1 || s.DownlinksDelivered != 1 {
		t.Errorf("late=%d delivered=%d under the new MID, want 1 1", s.ZoneMeasureLate, s.DownlinksDelivered)
	}
	if n := len(r.e.sentMeasures[r.key]); n != 2 {
		t.Errorf("tracked measures = %d, want the old and the new MID", n)
	}
}

// silentRounds settles n rounds of a member that acks and never answers.
func (r *measureRig) silentRounds(n int) {
	r.t.Helper()
	for i := range n {
		d := r.push(18 + float64(i)/100)
		r.e.SettleZoneMeasure(r.wire, d.mid, d.seq)
		*r.now = r.now.Add(time.Minute)
	}
}

// TestMeasureSilenceReportsStateChangesOnly: a member that acks 10 zone
// measures in a row with no answer shows once, and once more when it answers
// again. A round between does not show.
func TestMeasureSilenceReportsStateChangesOnly(t *testing.T) {
	r := newMeasureRig(t)
	r.silentRounds(9)
	if got := r.e.TakeMeasureSilence(); len(got) != 0 {
		t.Fatalf("events after 9 rounds = %+v, want none", got)
	}
	r.silentRounds(1)
	got := r.e.TakeMeasureSilence()
	if len(got) != 1 || !got[0].Silent || got[0].Zone != 4 || got[0].Rounds != 10 || got[0].Device == "" {
		t.Fatalf("events after 10 rounds = %+v, want one silent event for zone 4", got)
	}
	r.silentRounds(5)
	if got := r.e.TakeMeasureSilence(); len(got) != 0 {
		t.Errorf("events after 15 rounds = %+v, want none: one line per change", got)
	}
	last := r.e.sentMeasures[r.key][len(r.e.sentMeasures[r.key])-1]
	r.answer("VA0000000001", last.mid, []byte{}, "2.05")
	got = r.e.TakeMeasureSilence()
	if len(got) != 1 || got[0].Silent || got[0].Zone != 4 || got[0].Rounds != 15 {
		t.Errorf("events after the answer = %+v, want one answered event after 15 rounds", got)
	}
	r.silentRounds(9)
	if got := r.e.TakeMeasureSilence(); len(got) != 0 {
		t.Errorf("events 9 rounds after the answer = %+v, want none: the count starts again", got)
	}
}

// TestMeasureSilenceStopsOnAnswerInTheWindow: an answer in the follow window
// and a 5.03 both show a member that talks, so they reset the count.
func TestMeasureSilenceStopsOnAnswerInTheWindow(t *testing.T) {
	r := newMeasureRig(t)
	r.silentRounds(10)
	r.e.TakeMeasureSilence()
	r.push(19)
	answerQueued(t, r.e, r.wire, "2.05")
	got := r.e.TakeMeasureSilence()
	if len(got) != 1 || got[0].Silent {
		t.Errorf("events after an answer in the window = %+v, want one answered event", got)
	}
	r.silentRounds(10)
	r.e.TakeMeasureSilence()
	r.push(19)
	answerQueued(t, r.e, r.wire, "5.03")
	if got := r.e.TakeMeasureSilence(); len(got) != 1 || got[0].Silent {
		t.Errorf("events after a 5.03 = %+v, want one answered event", got)
	}
}

// TestLateZoneMeasureAnswerClosesNoOtherWrite: the late answer names a MID that
// is not the head of the queue. The in-flight write at the head stays.
func TestLateZoneMeasureAnswerClosesNoOtherWrite(t *testing.T) {
	r := newMeasureRig(t)
	d := r.push(18.25)
	mid := d.mid
	r.e.SettleZoneMeasure(r.wire, d.mid, d.seq)
	if err := r.e.EnqueueChildLock("VA0000000001", 4, true); err != nil {
		t.Fatal(err)
	}
	head := r.attempt()
	if head.kind == zoneMeasureKind || !head.inFlight {
		t.Fatalf("head = %s inFlight=%t, want a write in flight", head.kind, head.inFlight)
	}
	r.answer("VA0000000001", mid, []byte{}, "2.05")
	q := r.e.queue[r.key]
	if len(q) != 1 || q[0] != head || !q[0].inFlight {
		t.Errorf("queue holds %d entries, want the write in flight alone", len(q))
	}
}

// TestZoneMeasureBusyAnswerEndsTheRound: a member that answers 5.03 re-reads
// its zone documents. A retry in the same round gets 5.03 again. The round ends
// with no new MID and no retry. The next measure goes out as a new push.
func TestZoneMeasureBusyAnswerEndsTheRound(t *testing.T) {
	r := newMeasureRig(t)
	first := r.push(18.25)
	mid := first.mid
	answerQueued(t, r.e, r.wire, "5.03")
	if n := r.e.Pending("VA0000000001"); n != 0 {
		t.Fatalf("pending = %d after the 5.03, want the round ended", n)
	}
	if _, ok, err := r.e.NextQueuedDownlink(r.key); err != nil || ok {
		t.Errorf("an attempt went out after the 5.03: ok=%t err=%v", ok, err)
	}
	s := r.e.Stats()
	if s.ZoneMeasureBusy != 1 || s.DownlinksDropped != 1 || s.DownlinksDelivered != 0 {
		t.Errorf("busy=%d dropped=%d delivered=%d, want 1 1 0", s.ZoneMeasureBusy, s.DownlinksDropped, s.DownlinksDelivered)
	}
	if h := r.e.history[r.key][0]; h.Result != "dropped" || h.Reason != "coap-5.03" || h.MID != mid {
		t.Errorf("history = %+v, want dropped coap-5.03 under %04x", h, mid)
	}
	second := r.push(18.5)
	if second.mid == mid {
		t.Errorf("next round reused MID %04x", mid)
	}
}

// TestCheckZoneMeasurePush: the push mode is one of the two, on a declared
// heating zone.
func TestCheckZoneMeasurePush(t *testing.T) {
	for _, tc := range []struct {
		zone int
		mode string
		want string
	}{
		{3, MeasurePushChange, ""},
		{3, MeasurePushMinute, ""},
		{0, MeasurePushChange, "not a heating zone"},
		{99, MeasurePushChange, "no zone 99"},
		{3, "hourly", "must be minute or change"},
	} {
		in := fixtureInstall(t)
		in.Options.ZoneMeasurePushes = map[int]string{tc.zone: tc.mode}
		err := in.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("zone %d mode %q: %v", tc.zone, tc.mode, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("zone %d mode %q: err=%v, want %q", tc.zone, tc.mode, err, tc.want)
		}
	}
}
