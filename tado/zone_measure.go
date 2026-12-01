package tado

// zone_measure: how a zone measure push of the owner ends. A member that acks
// the push at MAC level has the frame, and the coordinator sends the next
// value in the next round. A retry would cost airtime for a value that is old.
// A member can answer the 2.05 late, under the MID of an earlier attempt.

import (
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"time"
)

const (
	// sentMeasureKeep and sentMeasureAge bound the measures of a node that can
	// still take a late answer.
	sentMeasureKeep = 8
	sentMeasureAge  = 5 * time.Minute
	// MeasureSilentRounds is the number of rounds in a row that a member acks
	// and does not answer before the daemon reports it.
	MeasureSilentRounds = 10
	// reasonAckedNoAnswer is the history reason of a round that ended on the
	// MAC ACK alone.
	reasonAckedNoAnswer = "acked-no-answer"
)

// sentMeasure is one zone measure of a node. open is true while the measure
// waits in the queue or on the air. answered is true once its answer counted.
// dropped is true when its end counted in DownlinksDropped: a late answer then
// moves that count to the delivered one.
type sentMeasure struct {
	mid      uint16
	zone     int
	at       time.Time
	open     bool
	answered bool
	dropped  bool
}

// MeasureSilence reports a change in whether a member answers the zone
// measures: Silent when it acked MeasureSilentRounds rounds in a row with no
// answer, and not Silent when it answers again after Rounds of them.
type MeasureSilence struct {
	Zone   int
	Device string
	Rounds int
	Silent bool
}

// measureStreak counts the rounds in a row that one member acked with no
// answer for one zone.
type measureStreak struct {
	node string
	zone int
}

// TakeMeasureSilence returns the changes recorded since the last call.
func (e *EmuState) TakeMeasureSilence() []MeasureSilence {
	out := e.measureSilence
	e.measureSilence = nil
	return out
}

func (e *EmuState) measureUnanswered(key string, zone int) {
	if e.measureStreaks == nil {
		e.measureStreaks = map[measureStreak]int{}
	}
	k := measureStreak{key, zone}
	e.measureStreaks[k]++
	if e.measureStreaks[k] == MeasureSilentRounds {
		e.measureSilence = append(e.measureSilence, MeasureSilence{
			Zone: zone, Device: e.keyName(key), Rounds: MeasureSilentRounds, Silent: true,
		})
	}
}

func (e *EmuState) measureAnswered(key string, zone int) {
	k := measureStreak{key, zone}
	if n := e.measureStreaks[k]; n >= MeasureSilentRounds {
		e.measureSilence = append(e.measureSilence, MeasureSilence{Zone: zone, Device: e.keyName(key), Rounds: n})
	}
	delete(e.measureStreaks, k)
}

// keyName is the label of the node whose queue key is key.
func (e *EmuState) keyName(key string) string {
	wire, err := hex.DecodeString(key)
	if err != nil {
		return key
	}
	return e.name(wire)
}

// SettleZoneMeasure ends the round of the zone measure that the radio sent as
// attempt seq under mid, once a valid Enhanced ACK came and no CoAP answer
// followed in the follow window. A missing or invalid Enhanced ACK is not
// settled: the retries stay. The round counts in its own outcome, not as
// dropped: the member has the frame, and a late answer can still make it
// delivered. It reports whether a measure ended.
func (e *EmuState) SettleZoneMeasure(dstEUI []byte, mid uint16, seq byte) bool {
	key := hexEUI(dstEUI)
	q := e.queue[key]
	if len(q) == 0 {
		return false
	}
	d := q[0]
	if d.kind != zoneMeasureKind || !d.inFlight || d.tries == 0 || d.mid != mid || d.seq != seq {
		return false
	}
	e.queue[key] = q[1:]
	e.stats.ZoneMeasureUnanswered++
	e.recordDownlinkOutcome(key, d, "dropped", reasonAckedNoAnswer)
	e.measureUnanswered(key, d.zone)
	return true
}

// endBusyMeasure ends the round of the zone measure d, the head of the queue,
// that its node answered 5.03. The node re-reads its zone documents and holds
// the zone plane closed. A retry or a new MID would meet the same answer, so
// the next round carries the value.
func (e *EmuState) endBusyMeasure(key string, d *queuedDownlink) {
	e.queue[key] = e.queue[key][1:]
	e.stats.DownlinksDropped++
	e.stats.ZoneMeasureBusy++
	e.recordDownlinkOutcome(key, d, "dropped", "coap-5.03")
	e.measureAnswered(key, d.zone)
}

func (e *EmuState) noteMeasureSent(key string, mid uint16, zone int) {
	list := append(e.sentMeasures[key], sentMeasure{mid: mid, zone: zone, at: e.cfg.Now(), open: true})
	if len(list) > sentMeasureKeep {
		list = list[len(list)-sentMeasureKeep:]
	}
	e.sentMeasures[key] = list
}

// noteMeasureReminted tracks the measure under its new MID once a 5.xx made the
// daemon stamp it again. The answer under the old MID was the 5.xx, so that
// entry is closed with nothing left to count.
func (e *EmuState) noteMeasureReminted(key string, oldMID, newMID uint16, zone int) {
	list := e.sentMeasures[key]
	for i := range list {
		if list[i].mid == oldMID {
			list[i].open, list[i].answered = false, true
		}
	}
	e.noteMeasureSent(key, newMID, zone)
}

// noteMeasureOutcome closes the measure under mid. A delivered measure counts
// as answered. Any other end leaves it open to a late answer. A round that
// counted in DownlinksDropped is marked, so that a late answer takes it back.
func (e *EmuState) noteMeasureOutcome(key string, mid uint16, zone int, result, reason string) {
	list := e.sentMeasures[key]
	for i := range list {
		if list[i].mid == mid {
			list[i].open = false
			list[i].answered = result == "delivered"
			list[i].dropped = result == "dropped" && reason != reasonAckedNoAnswer
		}
	}
	if result == "delivered" {
		e.measureAnswered(key, zone)
	}
}

// lateMeasureAnswer takes a 2.05 ACK with an empty token that carries the MID
// of a recent zone measure of its sender, when that measure ended without an
// answer. The measure counts as delivered, even when a newer one of its zone
// went out since: a delivered measure updates no state, so the answer changes
// the counters and the history only. It closes no write of the queue.
func (e *EmuState) lateMeasureAnswer(key string, m *CoAPMessage) {
	if m.Type != "ACK" || m.Code != "2.05" || len(m.Token) != 0 {
		return
	}
	list := e.sentMeasures[key]
	now := e.cfg.Now()
	for i := range list {
		s := &list[i]
		if s.mid != m.MID || s.open || s.answered || now.Sub(s.at) > sentMeasureAge {
			continue
		}
		s.answered = true
		e.stats.ZoneMeasureLate++
		if s.dropped {
			e.stats.DownlinksDropped--
			s.dropped = false
		}
		e.stats.DownlinksDelivered++
		e.pushOutcome(key, DownlinkOutcome{
			Kind: zoneMeasureKind, Desc: "zone measure lid=" + strconv.Itoa(s.zone), MID: s.mid,
			Result: "delivered", Reason: "late-answer", Completed: now.UTC(),
		})
		e.measureAnswered(key, s.zone)
		return
	}
}

const (
	// MeasurePushMinute pushes the measure of an owned zone to every member
	// once a minute, and is the default.
	MeasurePushMinute = "minute"
	// MeasurePushChange pushes it when the zone temperature moved by 0.10 C or
	// the demand by 10 points since the last push, and at least every 5
	// minutes. These are the thresholds of the owner firmware. Experimental.
	MeasurePushChange = "change"
)

// ZoneMeasurePush returns when the measure of zone goes to its members.
func (o Options) ZoneMeasurePush(zone int) string {
	if v, ok := o.ZoneMeasurePushes[zone]; ok && v != "" {
		return v
	}
	return MeasurePushMinute
}

// CheckMeasurePush reports what is wrong with a push mode, or "".
func CheckMeasurePush(mode string) string {
	switch mode {
	case MeasurePushMinute, MeasurePushChange:
		return ""
	}
	return "must be " + MeasurePushMinute + " or " + MeasurePushChange
}

func (in *Install) checkZoneMeasurePush(c *issues) {
	for _, zone := range slices.Sorted(maps.Keys(in.Options.ZoneMeasurePushes)) {
		path := "options.zone_measure_push." + strconv.Itoa(zone)
		if msg := CheckMeasurePush(in.Options.ZoneMeasurePushes[zone]); msg != "" {
			c.errf(path, "%s", msg)
			continue
		}
		switch z, err := in.ZoneByNumber(zone); {
		case err != nil:
			c.errf(path, "no zone %d is declared", zone)
		case z.Kind != ZoneHeating:
			c.errf(path, "zone %d is not a heating zone", zone)
		}
	}
}
