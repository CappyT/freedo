package tado

import (
	"encoding/hex"
	"maps"
	"slices"
	"time"
)

// DemandChainReport is one zone or circuit report of the heat-demand chain that
// a daemon restart would lose: every report resource sends only the attributes
// that changed, and the thermostat repeats z/cpe only when 4160 moves by 5
// points, so an unchanged value stays unknown until it changes. Circuit tells a
// circuit report from a zone report. Tags maps a tag hex to the hex of its last
// raw value.
type DemandChainReport struct {
	Circuit bool
	ID      int
	Source  string
	At      time.Time
	Tags    map[string]string
}

// ExportDemandChain lists the zone reports, then the circuit reports, each in
// id order, with the raw values of their chain tags.
func (e *EmuState) ExportDemandChain() []DemandChainReport {
	var out []DemandChainReport
	add := func(circuit bool, store map[int]*demandReport, want map[string]bool) {
		for _, id := range slices.Sorted(maps.Keys(store)) {
			rep := store[id]
			tags := map[string]string{}
			for tag, val := range rep.raw {
				if want[tag] && len(val) > 0 {
					tags[tag] = hex.EncodeToString(val)
				}
			}
			if len(tags) > 0 {
				out = append(out, DemandChainReport{Circuit: circuit, ID: id, Source: rep.source, At: rep.updated, Tags: tags})
			}
		}
	}
	add(false, e.zoneRep, zoneDemandTags)
	add(true, e.circuitRep, circuitDemandTags)
	return out
}

// RestoreDemandChain puts back what ExportDemandChain listed. It takes only a
// zone or a circuit the installation declares, sets a tag only where the report
// has no value yet, and the source and the report time only while that time is
// zero, so a report that arrived first wins. A circuit demand it restores above
// 0 starts the demand clock now: the stop does not count toward
// BoilerDataStale. It returns the tags it set, or false when the installation
// does not declare the zone or the circuit.
func (e *EmuState) RestoreDemandChain(s DemandChainReport) (int, bool) {
	if e.inst == nil {
		return 0, false
	}
	store, want := e.zoneRep, zoneDemandTags
	if s.Circuit {
		if _, err := e.inst.CircuitByID(s.ID); err != nil {
			return 0, false
		}
		store, want = e.circuitRep, circuitDemandTags
	} else if _, err := e.inst.ZoneByNumber(s.ID); err != nil {
		return 0, false
	}
	rep := store[s.ID]
	if rep == nil {
		rep = &demandReport{raw: map[string][]byte{}}
	}
	prevDemand := rawInt(rep.raw["4080"])
	set := 0
	for _, tag := range slices.Sorted(maps.Keys(s.Tags)) {
		val, err := hex.DecodeString(s.Tags[tag])
		if !want[tag] || err != nil || len(val) == 0 || len(rep.raw[tag]) > 0 {
			continue
		}
		rep.raw[tag] = val
		set++
	}
	if set == 0 {
		return 0, true
	}
	if rep.updated.IsZero() {
		rep.source, rep.updated = s.Source, s.At
	}
	store[s.ID] = rep
	if s.Circuit {
		e.noteCircuitDemand(s.ID, prevDemand)
	}
	return set, true
}
