package tado

// zone_measure: how a zone measure push of the owner ends. A member that acks
// the push at MAC level has the frame, and the coordinator sends the next
// value in the next round. A retry would cost airtime for a value that is old.

// SettleZoneMeasure ends the round of the zone measure that the radio sent as
// attempt seq under mid, once a valid Enhanced ACK came and no CoAP answer
// followed in the follow window. A missing or invalid Enhanced ACK is not
// settled: the retries stay. It reports whether a measure ended.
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
	e.stats.DownlinksDropped++
	e.stats.ZoneMeasureUnanswered++
	e.recordDownlinkOutcome(key, d, "dropped", "acked-no-answer")
	return true
}
