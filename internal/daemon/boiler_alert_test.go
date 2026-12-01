package daemon

import (
	"encoding/hex"
	"slices"
	"testing"
	"time"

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

// staleHealthOf reads DataStale of GET /api/boiler.
func staleHealthOf(t *testing.T, url string) bool {
	t.Helper()
	var b struct {
		DataStale bool `json:"DataStale"`
	}
	if code := getBounded(t, url+"/api/boiler", &b); code != 200 {
		t.Fatalf("GET /api/boiler: status %d", code)
	}
	return b.DataStale
}

// demandPut feeds the circuit activity report of circuit id with the demand.
func demandPut(t *testing.T, d *daemon, in *tado.Install, mid uint16, id string, pct byte) {
	t.Helper()
	thermostatPut(t, d, in, mid, []string{"c", id, "act"}, tado.TLV{Tag: "4080", Val: []byte{pct}})
}

// stay advances the clock in 10 minute steps up to total and keeps the
// thermostat heard, as its sensor reports do.
func stay(t *testing.T, d *daemon, in *tado.Install, clock *testClock, total time.Duration, mid *uint16) {
	t.Helper()
	for done := time.Duration(0); done < total; done += 10 * time.Minute {
		clock.advance(10 * time.Minute)
		*mid++
		heardFrom(t, d, in, *mid)
	}
}

func monReport(t *testing.T, d *daemon, in *tado.Install, mid uint16, modulationPct byte) {
	t.Helper()
	thermostatPut(t, d, in, mid, []string{"hvac", "mon"}, tado.TLV{Tag: "0452", Val: []byte{0, modulationPct}})
}

// TestHealthWarnsWhenNoBoilerReportArrives: while a circuit demands heat, the
// warning rises 70 minutes after the last hvac/mon report and clears when a
// report brings a new value.
func TestHealthWarnsWhenNoBoilerReportArrives(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7300)
	monReport(t, d, in, 0x7301, 50)
	demandPut(t, d, in, 0x7302, "1", 100)

	stay(t, d, in, clock, 70*time.Minute, &mid)
	if staleHealthOf(t, url) {
		t.Fatal("warning after exactly 70 minutes, want it only after more")
	}
	clock.advance(time.Second)
	if !staleHealthOf(t, url) {
		t.Fatal("no warning after 70 minutes and one second without an hvac/mon report under demand")
	}
	monReport(t, d, in, 0x7303, 55)
	if staleHealthOf(t, url) {
		t.Error("warning still raised after a new hvac/mon report with a new value")
	}
}

// An idle plant sends no hvac/mon report between burns, for hours in summer. The
// silence is no problem while no circuit demands heat.
func TestHealthRaisesNoStaleWarningForAnIdlePlant(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7340)
	monReport(t, d, in, 0x7341, 0)
	demandPut(t, d, in, 0x7342, "1", 0)
	stay(t, d, in, clock, 8*time.Hour, &mid)
	if staleHealthOf(t, url) {
		t.Error("warning for a plant with no demand and no hvac/mon report for 8 hours")
	}
}

// The demand clock belongs to a circuit: a report of circuit 2 that drops its
// demand must not stop the clock of circuit 1.
func TestHealthKeepsTheDemandClockOfEachCircuit(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7380)
	monReport(t, d, in, 0x7381, 40)
	demandPut(t, d, in, 0x7382, "1", 100)
	// The reports repeat one value, so only the frozen values rule can fire.
	for i := range 7 {
		stay(t, d, in, clock, 10*time.Minute, &mid)
		monReport(t, d, in, 0x7390+uint16(i), 40)
		if i == 2 {
			demandPut(t, d, in, 0x7383, "2", 0)
		}
	}
	clock.advance(time.Second)
	if !staleHealthOf(t, url) {
		t.Error("no warning 70 minutes after circuit 1 began to demand heat: a report of circuit 2 stopped its clock")
	}
	demandPut(t, d, in, 0x7384, "1", 0)
	if staleHealthOf(t, url) {
		t.Error("warning still raised after the demand of circuit 1 fell to 0")
	}
}

// The warning is not a communication problem: the flags of /api/health and
// /api/nodes keep the radio link flags only.
func TestHealthKeepsTheStaleWarningOutOfTheCommunicationWarnings(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x73c0)
	monReport(t, d, in, 0x73c1, 40)
	demandPut(t, d, in, 0x73c2, "1", 100)
	stay(t, d, in, clock, 80*time.Minute, &mid)
	if !staleHealthOf(t, url) {
		t.Fatal("no stale warning on /api/boiler")
	}
	if got := alertHealthOf(t, url).device(t, moduleThermostat).CommsWarnings; len(got) != 0 {
		t.Errorf("commsWarnings = %v, want none", got)
	}
	if alerts := alertHealthOf(t, url).alerts()[moduleThermostat]; slices.Contains(alerts, "boilerDataStale") {
		t.Errorf("alerts = %v, want no stale entry", alerts)
	}
}

// A frozen value is no problem while no circuit asks for heat, and an idle
// boiler that repeats a report must not raise the warning.
func TestHealthRaisesNoStaleWarningWithoutDemand(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7400)
	for range 6 {
		monReport(t, d, in, mid, 0)
		stay(t, d, in, clock, 30*time.Minute, &mid)
		mid++
	}
	if staleHealthOf(t, url) {
		t.Error("warning for repeated reports with no heat demand, want none")
	}
}

// A boiler whose reports repeat the same values while a circuit demands heat for
// 70 minutes is frozen. A changed value restarts the count.
func TestHealthWarnsWhenBoilerValuesFreezeUnderDemand(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7500)
	monReport(t, d, in, 0x7501, 40)
	thermostatPut(t, d, in, 0x7502, []string{"c", "1", "act"}, tado.TLV{Tag: "4080", Val: []byte{100}})

	repeat := func() {
		mid++
		monReport(t, d, in, mid, 40)
		stay(t, d, in, clock, 30*time.Minute, &mid)
	}
	repeat()
	repeat()
	if staleHealthOf(t, url) {
		t.Fatal("warning after 60 minutes of frozen values, want none yet")
	}
	clock.advance(11 * time.Minute)
	mid++
	heardFrom(t, d, in, mid)
	mid++
	monReport(t, d, in, mid, 40)
	if !staleHealthOf(t, url) {
		t.Fatal("no warning after 71 minutes of frozen values under demand")
	}
	mid++
	monReport(t, d, in, mid, 55)
	if staleHealthOf(t, url) {
		t.Error("warning still raised after a value changed")
	}
}

// The demand clock starts when the demand rises: a boiler that idled with
// constant values and then gets a call for heat has not frozen yet.
func TestHealthCountsFrozenValuesFromTheStartOfTheDemand(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7600)
	for range 3 {
		mid++
		monReport(t, d, in, mid, 0)
		stay(t, d, in, clock, 30*time.Minute, &mid)
	}
	thermostatPut(t, d, in, 0x7602, []string{"c", "1", "act"}, tado.TLV{Tag: "4080", Val: []byte{100}})
	mid++
	monReport(t, d, in, mid, 0)
	if staleHealthOf(t, url) {
		t.Error("warning at the start of a demand after an hour of constant idle values, want none")
	}
}

// A restart must not count the time the daemon was down: the stored report time
// is older than 70 minutes at the start, and the demand clock starts with the
// first demand report after it.
func TestHealthCountsBoilerSilenceFromTheStartOfTheDaemon(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	restored, err := d.do(func(e *tado.EmuState) (any, error) {
		_, ok := e.RestoreHVACMon(tado.HVACMonNode{
			Node: wireOf(t, in, moduleThermostat), At: clock.now().Add(-3 * time.Hour),
			Tags: map[string]string{"0452": "0032"},
		})
		return ok, nil
	})
	if err != nil || !restored.(bool) {
		t.Fatalf("restore: %v %v", restored, err)
	}
	mid := uint16(0x7700)
	demandPut(t, d, in, 0x7701, "1", 100)
	if staleHealthOf(t, url) {
		t.Fatal("warning at the start with a stored report of 3 hours ago, want the silence counted from the start")
	}
	stay(t, d, in, clock, 80*time.Minute, &mid)
	if !staleHealthOf(t, url) {
		t.Error("no warning 80 minutes after the start with a demand and no new report")
	}
}

func TestHealthRaisesNoStaleWarningForAPlantWithoutBoiler(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, func(in *tado.Install) {
		off := true
		in.Options.NoBoiler = &off
	})
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7800)
	monReport(t, d, in, 0x7801, 50)
	stay(t, d, in, clock, 120*time.Minute, &mid)
	if staleHealthOf(t, url) {
		t.Error("warning on a plant that declares no boiler")
	}
}

// A thermostat that never sent an hvac/mon report and has no module id drives
// no boiler bus: the interface module alert names that cure.
func TestHealthRaisesNoStaleWarningForAThermostatWithNoBoilerBus(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	mid := uint16(0x7900)
	heardFrom(t, d, in, 0x7901)
	stay(t, d, in, clock, 120*time.Minute, &mid)
	if staleHealthOf(t, url) {
		t.Error("warning for a thermostat with no module id and no boiler report")
	}
}
