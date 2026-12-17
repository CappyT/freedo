package tado

import (
	"strings"
	"time"
)

// The commercial bridge reads z/extui?lid=pzh from each device after a start and
// writes its own z/s and z/p endpoints where the device holds others. A device
// pushes each zone block to the z/s endpoint and lights its sync icon while that
// push stays without an answer. See "Zone owner, measure and state pushes" in
// docs/PROTOCOL.md.

const (
	extuiResource = "z/extui"
	extuiQueryPZH = "lid=pzh"
	// extuiReadSpacing is the shortest time between two automatic z/extui reads.
	extuiReadSpacing = 30 * time.Second
	// extuiReadRetry is the wait before a read that got no answer is sent again, and
	// extuiReadTries the reads a device gets in one run when none is answered.
	extuiReadRetry = 10 * time.Minute
	extuiReadTries = 4
	// extuiCodeUnset is the answer of a valve that holds no endpoints, as a valve
	// paired again answers before its first write.
	extuiCodeUnset = "4.06"
)

// extuiAsk is a z/extui read of ReadExtui that has no answer yet.
type extuiAsk struct {
	at    time.Time
	tries int
}

// ReadExtui queues a GET z/extui?lid=pzh for the first declared valve or wall
// thermostat that this run did not ask yet, and returns its wire EUI hex, ""
// when it queues nothing. One answered read per device per run, two reads stay
// extuiReadSpacing apart, and an unarmed radio queues nothing. A read that got
// no answer is sent again after extuiReadRetry, up to extuiReadTries reads in
// all. The answer decides the write: see noteExtuiRead.
func (e *EmuState) ReadExtui(now time.Time) string {
	if !e.armed() || e.cfg.NoAutoQueue || e.inst == nil || e.extuiReadAt.Add(extuiReadSpacing).After(now) {
		return ""
	}
	for i := range e.inst.Devices {
		dev := &e.inst.Devices[i]
		if dev.Kind != KindValve && dev.Kind != KindThermostat {
			continue
		}
		wire := dev.WireEUI()
		if len(wire) != 8 {
			continue
		}
		key := hexEUI(wire)
		ask, waiting := e.extuiAsks[key]
		if e.extuiReads[key] && (!waiting || ask.tries >= extuiReadTries || now.Before(ask.at.Add(extuiReadRetry))) {
			continue
		}
		if !e.extuiReads[key] {
			ask = extuiAsk{}
		}
		e.extuiReads[key] = true
		e.extuiAsks[key] = extuiAsk{at: now, tries: ask.tries + 1}
		e.extuiReadAt = now
		if err := e.EnqueueGet(key, extuiResource, []string{"z", "extui"}, []string{extuiQueryPZH}); err != nil {
			e.log.Log("Extui", dev.Ref(), "", rsnBuildFail+" extui read "+err.Error(), "")
			return ""
		}
		resultKey := activeGetResultKey(wire, extuiResource, []string{extuiQueryPZH})
		for k, pending := range e.pendGet {
			if k.eui == key && pending.resultKey == resultKey {
				pending.extuiRead = true
			}
		}
		return key
	}
	return ""
}

// noteExtuiRead takes the answer to the z/extui read of ReadExtui. A 2.05 that
// holds other endpoints than ours, or none, gets the write of ours, and so does
// extuiCodeUnset. Any other answer gets nothing: the next run reads again. A
// write that the API queued for the device in the meantime wins: it gets no
// second write.
func (e *EmuState) noteExtuiRead(src []byte, code string, body []byte) {
	delete(e.extuiAsks, hexEUI(src))
	if code == extuiCodeUnset {
		code, body = "2.05", nil
	}
	if code != "2.05" || e.cfg.NoAutoQueue {
		return
	}
	state, meas, err := extuiDefaultEndpoints(e.selfEUI)
	if err != nil || extuiHolds(body, state, meas) {
		return
	}
	for _, d := range e.queue[hexEUI(src)] {
		if d.kind == "extui" || d.kind == extuiAutoKind {
			return
		}
	}
	if err := e.enqueueExtuiPZH(hexEUI(src), "", "", extuiAutoKind); err != nil {
		e.log.Log("Extui", e.name(src), "", rsnBuildFail+" extui write "+err.Error(), "")
	}
}

// extuiHolds reports whether a z/extui body names state and meas as its two
// endpoints. A device can return the scheme with the value.
func extuiHolds(body []byte, state, meas string) bool {
	recs, err := parseAttrRecords(body, extuiMaxValue)
	if err != nil {
		return false
	}
	got := map[int]string{}
	for _, r := range recs {
		got[r.Tag] = strings.TrimPrefix(string(r.Val), "coap://")
	}
	return got[extuiTagState] == state && got[extuiTagMeas] == meas
}
