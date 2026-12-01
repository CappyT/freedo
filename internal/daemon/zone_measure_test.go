package daemon

import (
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"freedo/cc1101"
	"freedo/internal/radio"
	"freedo/tado"
)

// measureRig is a daemon on a test radio whose zone 3 the coordinator owns.
// earlyValve is the only member.
type measureRig struct {
	t   *testing.T
	in  *tado.Install
	d   *daemon
	emu *tado.EmuState
	rad *immediateTestRadio
	now *time.Time
}

func newMeasureRig(t *testing.T, queue bool) *measureRig {
	t.Helper()
	in := windowInstall(t, func(in *tado.Install) {
		in.Options.ZoneOwners = map[int]string{3: tado.ZoneOwnerCoordinator}
	})
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return now }
	emu := tado.NewEmu(cfg, tado.NewUnhandledLogger(io.Discard))
	rad := newImmediateTestRadio(!queue, nil)
	rad.cslQueue, rad.accept, rad.deliver = queue, queue, !queue
	d := newDaemon(in, emu, rad, false, "live")
	clock := newManualRetryClock()
	d.retryAfter, d.retryNow = clock.after, func() time.Time { return now }
	t.Cleanup(func() { close(d.done) })
	return &measureRig{t: t, in: in, d: d, emu: emu, rad: rad, now: &now}
}

// send queues a measure of zone 3 and puts its next attempt on the radio.
func (r *measureRig) send(tempC float64) tado.Action {
	r.t.Helper()
	if err := r.emu.EnqueueZoneMeasure(earlyValve, 3, tempC, 40, 500); err != nil {
		r.t.Fatal(err)
	}
	return r.dispatch()
}

func (r *measureRig) dispatch() tado.Action {
	r.t.Helper()
	before := len(r.rad.queuedAttempts())
	r.d.dispatchQueued(r.emu, earlyValve)
	attempts := r.rad.queuedAttempts()
	if len(attempts) != before+1 {
		r.t.Fatalf("attempts = %d, want %d", len(attempts), before+1)
	}
	return attempts[len(attempts)-1]
}

func (r *measureRig) queue() []tado.QueueEntry { return r.emu.Queue(earlyValve) }

func macAck() *cc1101.RxFrame { return &cc1101.RxFrame{CRCOK: true} }

// TestZoneMeasureAckedWithoutAnswerIsNotRetried: the member acks the push at
// MAC level and says nothing in the follow window. The round ends. The next
// round carries the new value.
func TestZoneMeasureAckedWithoutAnswerIsNotRetried(t *testing.T) {
	r := newMeasureRig(t, true)
	a := r.send(18.25)
	c := radio.CSLCompletion{Action: a, Result: &cc1101.CSLTxResult{Sent: 23, Ack: macAck()}}
	r.d.processCSLCompletion(c)
	if q := r.queue(); len(q) != 0 {
		t.Fatalf("queue = %+v, want the round ended", q)
	}
	if s := r.emu.Stats(); s.ZoneMeasureUnanswered != 1 || s.DownlinksSent != 1 {
		t.Errorf("unanswered=%d sent=%d, want 1 1", s.ZoneMeasureUnanswered, s.DownlinksSent)
	}
	if got := len(r.rad.queuedAttempts()); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

// TestZoneMeasureWithoutAckKeepsItsRetries: a push with no valid MAC ACK may
// not have reached the member. It keeps the retries of the queue.
func TestZoneMeasureWithoutAckKeepsItsRetries(t *testing.T) {
	for name, err := range map[string]error{
		"no ack":      errors.New("CSLTX got no Enhanced ACK"),
		"invalid ack": errors.New("CSLTX received invalid Enhanced ACK"),
		"none":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeasureRig(t, true)
			a := r.send(18.25)
			r.d.processCSLCompletion(radio.CSLCompletion{Action: a, Result: &cc1101.CSLTxResult{Sent: 23}, Err: err})
			q := r.queue()
			if len(q) != 1 || q[0].Tries != 1 || !q[0].InFlight {
				t.Fatalf("queue = %+v, want the measure kept after 1 try", q)
			}
			if s := r.emu.Stats(); s.ZoneMeasureUnanswered != 0 {
				t.Errorf("unanswered = %d, want 0", s.ZoneMeasureUnanswered)
			}
			*r.now = r.now.Add(time.Minute)
			second := r.dispatch()
			if !strings.Contains(second.Reason, "try=2") {
				t.Errorf("second attempt = %q, want try=2", second.Reason)
			}
		})
	}
}

// TestZoneMeasureAnsweredInTheFollowWindowIsDelivered: an answer that the
// follow window carried closes the measure as delivered, not as unanswered.
func TestZoneMeasureAnsweredInTheFollowWindowIsDelivered(t *testing.T) {
	r := newMeasureRig(t, true)
	a := r.send(18.25)
	answer := uplinkFrame(t, r.in, earlyValve, true, tado.CoAPReq{Type: "ACK", Code: "2.05", MID: a.QueueMID, Token: []byte{}})
	r.d.processCSLCompletion(radio.CSLCompletion{
		Action: a, Result: &cc1101.CSLTxResult{Sent: 23, Ack: macAck()}, Frames: [][]byte{answer},
	})
	if q := r.queue(); len(q) != 0 {
		t.Fatalf("queue = %+v, want the measure closed", q)
	}
	if s := r.emu.Stats(); s.ZoneMeasureUnanswered != 0 || s.DownlinksDelivered != 1 {
		t.Errorf("unanswered=%d delivered=%d, want 0 1", s.ZoneMeasureUnanswered, s.DownlinksDelivered)
	}
}

// TestZoneMeasureBusyAnswerIsNotRetried: the follow window carries a 5.03. The
// round ends with no retry, and the busy counter shows it.
func TestZoneMeasureBusyAnswerIsNotRetried(t *testing.T) {
	r := newMeasureRig(t, true)
	a := r.send(18.25)
	busy := uplinkFrame(t, r.in, earlyValve, true, tado.CoAPReq{Type: "ACK", Code: "5.03", MID: a.QueueMID, Token: []byte{}})
	r.d.processCSLCompletion(radio.CSLCompletion{
		Action: a, Result: &cc1101.CSLTxResult{Sent: 23, Ack: macAck()}, Frames: [][]byte{busy},
	})
	if q := r.queue(); len(q) != 0 {
		t.Fatalf("queue = %+v, want the round ended", q)
	}
	*r.now = r.now.Add(time.Minute)
	r.d.dispatchQueued(r.emu, earlyValve)
	if got := len(r.rad.queuedAttempts()); got != 1 {
		t.Errorf("attempts = %d, want 1: no retry after the 5.03", got)
	}
	s := r.emu.Stats()
	if s.ZoneMeasureBusy != 1 || s.ZoneMeasureUnanswered != 0 {
		t.Errorf("busy=%d unanswered=%d, want 1 0", s.ZoneMeasureBusy, s.ZoneMeasureUnanswered)
	}
	downlink, _ := r.d.healthEngine(r.emu, true)["downlink"].(map[string]any)
	if measure, _ := downlink["measure"].(map[string]any); measure["busy"] != 1 {
		t.Errorf("downlink.measure = %v, want busy 1", measure)
	}
}

// TestZoneMeasureImmediateAckedWithoutAnswer: the radio that sends at once,
// with no completion, reports the Enhanced ACK in the result. The round ends
// the same way.
func TestZoneMeasureImmediateAckedWithoutAnswer(t *testing.T) {
	r := newMeasureRig(t, false)
	r.send(18.25)
	if q := r.queue(); len(q) != 0 {
		t.Fatalf("queue = %+v, want the round ended", q)
	}
	if s := r.emu.Stats(); s.ZoneMeasureUnanswered != 1 {
		t.Errorf("unanswered = %d, want 1", s.ZoneMeasureUnanswered)
	}
}

// TestHealthCountsAckedZoneMeasures: a round that ended with an ACK and no
// answer shows in downlink.measure.ackedNoAnswer, and the answer that came
// late shows in downlink.measure.late.
func TestHealthCountsAckedZoneMeasures(t *testing.T) {
	r := newMeasureRig(t, true)
	a := r.send(18.25)
	r.d.processCSLCompletion(radio.CSLCompletion{Action: a, Result: &cc1101.CSLTxResult{Sent: 23, Ack: macAck()}})
	measure := func() map[string]any {
		downlink, _ := r.d.healthEngine(r.emu, true)["downlink"].(map[string]any)
		m, _ := downlink["measure"].(map[string]any)
		return m
	}
	if m := measure(); m["ackedNoAnswer"] != 1 || m["late"] != 0 {
		t.Errorf("downlink.measure = %v, want ackedNoAnswer 1 and late 0", m)
	}
	r.d.handleFrame(uplinkFrame(t, r.in, earlyValve, true, tado.CoAPReq{Type: "ACK", Code: "2.05", MID: a.QueueMID, Token: []byte{}}), false)
	if m := measure(); m["late"] != 1 {
		t.Errorf("downlink.measure = %v, want late 1", m)
	}
	downlink, _ := r.d.healthEngine(r.emu, true)["downlink"].(map[string]any)
	sent, delivered, dropped := downlink["sent"].(int), downlink["delivered"].(int), downlink["dropped"].(int)
	if delivered != 1 || dropped != 0 || delivered+dropped > sent {
		t.Errorf("downlink sent=%d delivered=%d dropped=%d, want the push counted once: delivered 1, dropped 0, delivered+dropped <= sent", sent, delivered, dropped)
	}
}

// TestZoneMeasureUplinkPathSettles: on a radio with no CSL queue, a queued
// measure that an uplink of the member carries ends the same way as one that
// the dispatch sends: the member acked it and the round ends.
func TestZoneMeasureUplinkPathSettles(t *testing.T) {
	r := newMeasureRig(t, false)
	if err := r.emu.EnqueueZoneMeasure(earlyValve, 3, 18.25, 40, 500); err != nil {
		t.Fatal(err)
	}
	r.d.handleFrame(uplinkFrame(t, r.in, earlyValve, true, tado.CoAPReq{Type: "NON", Code: "0.03", MID: 0x7777, Token: []byte{1}, Path: []string{"d", "x"}}), true)
	if got := len(r.rad.queuedAttempts()); got != 1 {
		t.Fatalf("attempts = %d, want the measure sent once", got)
	}
	if q := r.queue(); len(q) != 0 {
		t.Errorf("queue = %+v, want the round ended", q)
	}
	if s := r.emu.Stats(); s.ZoneMeasureUnanswered != 1 {
		t.Errorf("unanswered = %d, want 1", s.ZoneMeasureUnanswered)
	}
}

// TestZoneMeasureSilentMemberIsLogged: a member that acks 10 zone measures in a
// row with no answer gets one log line, not one per round, and one more line
// when it answers again.
func TestZoneMeasureSilentMemberIsLogged(t *testing.T) {
	r := newMeasureRig(t, true)
	logs := captureLog(t)
	round := func() tado.Action {
		a := r.send(18.25)
		r.d.processCSLCompletion(radio.CSLCompletion{Action: a, Result: &cc1101.CSLTxResult{Sent: 23, Ack: macAck()}})
		*r.now = r.now.Add(time.Minute)
		r.d.tickZoneOwners(r.emu)
		return a
	}
	silent := regexp.MustCompile(`zone 3: \S+ acked 10 zone measures in a row with no answer`)
	for range 9 {
		round()
	}
	if silent.MatchString(logs.String()) {
		t.Fatalf("a line after 9 rounds:\n%s", logs)
	}
	var last tado.Action
	for range 4 {
		last = round()
	}
	if n := len(silent.FindAllString(logs.String(), -1)); n != 1 {
		t.Errorf("silent lines after 13 rounds = %d, want 1:\n%s", n, logs)
	}
	r.d.handleFrame(uplinkFrame(t, r.in, earlyValve, true, tado.CoAPReq{Type: "ACK", Code: "2.05", MID: last.QueueMID, Token: []byte{}}), false)
	r.d.tickZoneOwners(r.emu)
	again := regexp.MustCompile(`zone 3: \S+ answered a zone measure again after 13 in a row with no answer`)
	if n := len(again.FindAllString(logs.String(), -1)); n != 1 {
		t.Errorf("answered lines = %d, want 1:\n%s", n, logs)
	}
}
