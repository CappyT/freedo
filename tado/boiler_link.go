package tado

import (
	"slices"
	"strings"
	"time"
)

// BoilerDataStaleAfter is how long the boiler data of the heat source may stay
// unchanged while a circuit demands heat before the daemon warns. A plant that
// heats sends hvac/mon reports at least every 30 minutes (measured: the longest
// gap of a heating day was 17.5 minutes), so 70 minutes allow two missed repeats
// and a margin. An idle plant sends none for hours: with no demand, no limit
// applies.
const BoilerDataStaleAfter = 70 * time.Minute

func isHVACMon(uri string) bool {
	path, _, _ := strings.Cut(uri, "?")
	return normalizeResource(path) == resHVACMon
}

// noteCircuitDemand starts the demand clock of circuit id when its demand rises
// above 0 and stops it when it falls to 0. prev is the demand before the report.
func (e *EmuState) noteCircuitDemand(id, prev int) {
	rep := e.circuitRep[id]
	if rep == nil {
		return
	}
	switch now := rawInt(rep.raw["4080"]); {
	case now == 0:
		rep.demandSince = time.Time{}
	case prev == 0:
		rep.demandSince = e.cfg.Now()
	}
}

// demandSince returns when the oldest call for heat of the circuits began, and
// false while no circuit demands heat.
func (e *EmuState) demandSince() (time.Time, bool) {
	var since time.Time
	for _, rep := range e.circuitRep {
		if !rep.demandSince.IsZero() && (since.IsZero() || rep.demandSince.Before(since)) {
			since = rep.demandSince
		}
	}
	return since, !since.IsZero()
}

// BoilerDataStale reports whether the boiler data of the heat source dev is
// stale at now: a circuit demands heat and no hvac/mon report changed a value
// for BoilerDataStaleAfter since the demand began or the last change, whichever
// is later. A silent boiler and a boiler that repeats frozen values read the
// same. With no demand the data is never stale: an idle plant is silent. Neither
// clock survives a restart, so the time the daemon was down is not counted. A
// thermostat that never sent an hvac/mon report and has no interface module id
// drives no boiler bus, and another alert names that cure.
func (e *EmuState) BoilerDataStale(dev *Device, now time.Time) bool {
	ns := e.nodes[hexEUI(dev.WireEUI())]
	if ns == nil || ns.hvacMonAt.IsZero() && e.InterfaceModuleState(dev).Module == nil {
		return false
	}
	since, ok := e.demandSince()
	if !ok {
		return false
	}
	return now.Sub(latest(since, ns.hvacChangedAt)) > BoilerDataStaleAfter
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// BoilerFaultState is the fault of the last hvac/codes report of a thermostat.
type BoilerFaultState struct {
	Codes      []uint32
	Diagnostic *uint16
}

// BoilerFault returns the fault the last hvac/codes report of dev holds, with or
// without an OEM code. It returns false when the boiler holds none or has not
// reported.
func (e *EmuState) BoilerFault(dev *Device) (BoilerFaultState, bool) {
	ns := e.nodes[hexEUI(dev.WireEUI())]
	if ns == nil || !ns.fault {
		return BoilerFaultState{}, false
	}
	return BoilerFaultState{Codes: slices.Clone(ns.faultCodes), Diagnostic: ns.diagCode}, true
}
