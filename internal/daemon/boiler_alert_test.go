package daemon

import (
	"encoding/hex"
	"slices"
	"testing"

	"freedo/tado"
)

// thermostatPut feeds a PUT of the wall thermostat on a boiler bus or circuit
// resource.
func thermostatPut(t *testing.T, d *daemon, in *tado.Install, mid uint16, path []string, tlvs ...tado.TLV) {
	t.Helper()
	var body []byte
	for _, tlv := range tlvs {
		body = append(body, tlv.Encode()...)
	}
	feed(t, d, in, moduleThermostat, false, tado.CoAPReq{
		Type: "CON", Code: "0.03", MID: mid, Path: append([]string{"h", "7654321"}, path...), Payload: body,
	})
}

func faultEntry(wire string) tado.TLV {
	val, err := hex.DecodeString(wire)
	if err != nil {
		panic(err)
	}
	return tado.TLV{Tag: "0460", Val: val}
}

type boilerAlertEntry struct {
	Device         string   `json:"device"`
	Alerts         []string `json:"alerts"`
	FaultCodes     []uint32 `json:"faultCodes"`
	DiagnosticCode *uint16  `json:"diagnosticCode"`
}

func boilerAlertOf(t *testing.T, url string) *boilerAlertEntry {
	t.Helper()
	var h struct {
		Alerts []boilerAlertEntry `json:"alerts"`
	}
	if code := getBounded(t, url+"/api/health", &h); code != 200 {
		t.Fatalf("GET /api/health: status %d", code)
	}
	for i := range h.Alerts {
		if h.Alerts[i].Device == moduleThermostat && slices.Contains(h.Alerts[i].Alerts, alertBoilerFault) {
			return &h.Alerts[i]
		}
	}
	return nil
}

// TestHealthRaisesBoilerFaultOnTheHeatSource: an hvac/codes report with the
// fault entry 0460=000affff and a diagnostic code raises boilerFault on the
// wall thermostat with both codes, and a report without the entry clears it.
func TestHealthRaisesBoilerFaultOnTheHeatSource(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	heardFrom(t, d, in, 0x7201)

	if a := boilerAlertOf(t, url); a != nil {
		t.Fatalf("boiler fault before any report: %+v", a)
	}
	thermostatPut(t, d, in, 0x7202, []string{"hvac", "codes"}, faultEntry("000affff"), faultEntry("ffff04d2"))
	a := boilerAlertOf(t, url)
	if a == nil {
		t.Fatal("no boilerFault alert on the thermostat after the fault report")
	}
	if !slices.Equal(a.FaultCodes, []uint32{10}) || a.DiagnosticCode == nil || *a.DiagnosticCode != 0x04d2 {
		t.Errorf("alert codes = %v diagnostic = %v, want [10] and 1234", a.FaultCodes, a.DiagnosticCode)
	}

	thermostatPut(t, d, in, 0x7203, []string{"hvac", "codes"}, faultEntry("ff00ffff"))
	if a := boilerAlertOf(t, url); a == nil || len(a.FaultCodes) != 0 || a.DiagnosticCode != nil {
		t.Errorf("alert after a fault without a code = %+v, want it raised with no codes and no diagnostic code", a)
	}

	thermostatPut(t, d, in, 0x7204, []string{"hvac", "codes"}, tado.TLV{Tag: "015d", Val: []byte{0, 71}})
	if a := boilerAlertOf(t, url); a != nil {
		t.Errorf("alert after a report with no fault entry = %+v, want it cleared", a)
	}
}
