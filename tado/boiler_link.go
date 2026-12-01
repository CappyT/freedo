package tado

import (
	"slices"
	"strings"
	"time"
)

// BoilerDataStaleAfter is how long the boiler data of the heat source may stay
// without a new hvac/mon report, or unchanged while a circuit demands heat,
// before the daemon warns. The thermostat repeats a report group at least every
// 30 minutes (firmware static analysis, see docs/PROTOCOL.md), so 70 minutes
// allow two missed repeats and a margin.
const BoilerDataStaleAfter = 70 * time.Minute

// WarnBoilerDataStale is the name of the boiler data warning. It travels in the
// communication warnings of the heat source device.
const WarnBoilerDataStale = "boilerDataStale"

func isHVACMon(uri string) bool {
	path, _, _ := strings.Cut(uri, "?")
	return normalizeResource(path) == resHVACMon
}

// noteCircuitDemand starts the demand clock when the circuit demand rises above
// 0 and stops it when it falls to 0.
func (ns *NodeState) noteCircuitDemand(prev, val []byte, at time.Time) {
	switch {
	case rawInt(val) == 0:
		ns.demandSince = time.Time{}
	case rawInt(prev) == 0:
		ns.demandSince = at
	}
}

// BoilerDataStale reports whether the boiler data of the heat source dev is
// stale at now. It is stale when no hvac/mon report arrived for
// BoilerDataStaleAfter, or when none changed a value for that long while the
// circuit demanded heat. floor is the time the daemon started listening: the
// silence of a time before it is not counted. A thermostat that never sent an
// hvac/mon report and has no interface module id drives no boiler bus, and
// another alert names that cure.
func (e *EmuState) BoilerDataStale(dev *Device, now, floor time.Time) bool {
	ns := e.nodes[hexEUI(dev.WireEUI())]
	if ns == nil || ns.hvacMonAt.IsZero() && e.InterfaceModuleState(dev).Module == nil {
		return false
	}
	if now.Sub(latest(floor, ns.hvacMonAt)) > BoilerDataStaleAfter {
		return true
	}
	if ns.demandSince.IsZero() {
		return false
	}
	return now.Sub(latest(floor, ns.hvacChangedAt, ns.demandSince)) > BoilerDataStaleAfter
}

func latest(times ...time.Time) time.Time {
	out := times[0]
	for _, t := range times[1:] {
		if t.After(out) {
			out = t
		}
	}
	return out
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
