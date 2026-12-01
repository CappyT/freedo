package daemon

import "freedo/tado"

// alertBoilerFault is raised on the heat source thermostat while the boiler
// reports a fault. The alert entry carries faultCodes and diagnosticCode.
const alertBoilerFault = "boilerFault"

// boilerFaultFields are the keys the boiler fault adds to its alert entry.
func boilerFaultFields(f tado.BoilerFaultState) map[string]any {
	codes := f.Codes
	if codes == nil {
		codes = []uint32{}
	}
	var diagnostic any
	if f.Diagnostic != nil {
		diagnostic = *f.Diagnostic
	}
	return map[string]any{"faultCodes": codes, "diagnosticCode": diagnostic}
}
