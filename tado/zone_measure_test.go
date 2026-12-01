package tado

import (
	"io"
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
// own reason, and the delivery counters do not count it as delivered.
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
	if s.ZoneMeasureUnanswered != 1 || s.DownlinksDropped != 1 || s.DownlinksDelivered != 0 {
		t.Errorf("unanswered=%d dropped=%d delivered=%d, want 1 1 0", s.ZoneMeasureUnanswered, s.DownlinksDropped, s.DownlinksDelivered)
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
