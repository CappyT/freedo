package tado

import "slices"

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
