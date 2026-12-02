package tado

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Times of the boiler data in the view. Every body is synthetic.

func isTime(p *time.Time, want time.Time) bool { return p != nil && p.Equal(want) }

// TestBoilerReportAt: ReportAt follows every hvac/mon report, changed or not,
// and the clock of the last change moves only with a new value.
func TestBoilerReportAt(t *testing.T) {
	now := time.Date(2026, 1, 5, 7, 0, 0, 0, time.FixedZone("CET", 3600))
	e := NewEmu(EmuConfig{TxCounter: 100000, CSLPhase: 0x1234, Now: func() time.Time { return now }}, nil)
	if b := e.Snapshot().Boiler; b.ReportAt != nil || b.CircuitDemandAt != nil {
		t.Fatalf("times before any report = %v and %v, want null", b.ReportAt, b.CircuitDemandAt)
	}
	raw, err := json.Marshal(e.Snapshot().Boiler)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"ReportAt":null`, `"CircuitDemandAt":null`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("view before any report = %s, want %s", raw, want)
		}
	}

	ns := e.node(mustB(hvacNode))
	hvacReport(e, resHVACMon, TLV{Tag: "0452", Val: []byte{0x00, 0x35}})
	first := now
	if b := e.Snapshot().Boiler; !isTime(b.ReportAt, first) || b.CircuitDemandAt != nil {
		t.Fatalf("after the first report: ReportAt %v, CircuitDemandAt %v, want %v and null", b.ReportAt, b.CircuitDemandAt, first)
	}
	if !ns.hvacChangedAt.Equal(first) {
		t.Fatalf("hvacChangedAt = %v, want %v", ns.hvacChangedAt, first)
	}

	// The same value again: the report is new, the value is not.
	now = now.Add(10*time.Minute + 400*time.Millisecond)
	hvacReport(e, resHVACMon, TLV{Tag: "0452", Val: []byte{0x00, 0x35}})
	second := now.Truncate(time.Second)
	b := e.Snapshot().Boiler
	if !isTime(b.ReportAt, second) {
		t.Errorf("ReportAt after an unchanged report = %v, want %v", b.ReportAt, second)
	}
	if !ns.hvacChangedAt.Equal(first) {
		t.Errorf("hvacChangedAt after an unchanged report = %v, want %v kept", ns.hvacChangedAt, first)
	}
	raw, err = json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"ReportAt":"2026-01-05T06:10:00Z"`; !strings.Contains(string(raw), want) {
		t.Errorf("view = %s, want %s: UTC to the second", raw, want)
	}

	// Another boiler bus resource is no hvac/mon report.
	now = now.Add(time.Minute)
	hvacReport(e, resHVACMaint, TLV{Tag: "0463", Val: []byte{0, 0, 1, 0x2c}})
	if b := e.Snapshot().Boiler; !isTime(b.ReportAt, second) {
		t.Errorf("ReportAt after hvac/maint = %v, want %v kept", b.ReportAt, second)
	}
}

// TestBoilerCircuitDemandAt: CircuitDemandAt follows every report that carries
// the circuit demand, and no other report of the same resource.
func TestBoilerCircuitDemandAt(t *testing.T) {
	now := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	e := NewEmu(EmuConfig{TxCounter: 100000, CSLPhase: 0x1234, Now: func() time.Time { return now }}, nil)
	act := func(tlvs ...TLV) {
		e.cacheTLVs(e.node(mustB(hvacNode)), tlvs, "h/1/c/1/act", ClassData, "thermostat", "bridge", "")
	}
	act(TLV{Tag: "4080", Val: []byte{40}})
	first := now
	if b := e.Snapshot().Boiler; !isTime(b.CircuitDemandAt, first) || b.CircuitDemandPct != 40 || b.ReportAt != nil {
		t.Fatalf("after the demand: at %v, demand %d, ReportAt %v, want %v, 40 and null", b.CircuitDemandAt, b.CircuitDemandPct, b.ReportAt, first)
	}
	now = now.Add(5 * time.Minute)
	act(TLV{Tag: "2090", Val: []byte{1}})
	if b := e.Snapshot().Boiler; !isTime(b.CircuitDemandAt, first) {
		t.Errorf("CircuitDemandAt after a report with no demand = %v, want %v kept", b.CircuitDemandAt, first)
	}
	now = now.Add(time.Minute)
	act(TLV{Tag: "4080"})
	if at := e.node(mustB(hvacNode)).circuitDemandAt; !at.Equal(first) {
		t.Errorf("time of the demand after a 4080 with no value = %v, want %v kept", at, first)
	}
	now = now.Add(5 * time.Minute)
	act(TLV{Tag: "4080", Val: []byte{40}})
	if b := e.Snapshot().Boiler; !isTime(b.CircuitDemandAt, now) {
		t.Errorf("CircuitDemandAt after the same demand again = %v, want %v", b.CircuitDemandAt, now)
	}
}

// twoBoilerInstall has two circuits, each with its own wall thermostat.
func twoBoilerInstall(t *testing.T) *Install {
	t.Helper()
	in, err := Parse([]byte(`
version: 1
home_id: 7654321
network_key: "000102030405060708090a0b0c0d0e0f"
coordinator:
  eui: "1000000000c51b00"
devices:
  - {kind: thermostat, eui: "2000000000c51b00", serial: RU0000000001, label: hall}
  - {kind: thermostat, eui: "2100000000c51b00", serial: RU0000000002, label: loft}
  - {kind: valve, eui: "3000000000c51b00", serial: VA0000000001, label: study}
  - {kind: valve, eui: "3100000000c51b00", serial: VA0000000002, label: attic}
zones:
  - {number: 4, name: study, kind: heating, circuit: 1, members: [VA0000000001], reporter: VA0000000001}
  - {number: 5, name: attic, kind: heating, circuit: 2, members: [VA0000000002], reporter: VA0000000002}
circuits:
  - {id: 1, name: lower, heat_source: RU0000000001}
  - {id: 2, name: upper, heat_source: RU0000000002}
`))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// TestBoilerTimesOfTwoHeatSources: the single view takes each time from the node
// that gives the value, so an old value does not read as fresh. The view of a
// circuit takes the time of its own heat source.
func TestBoilerTimesOfTwoHeatSources(t *testing.T) {
	in := twoBoilerInstall(t)
	now := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return now }
	e := NewEmu(cfg, nil)
	// loft has the higher short address: the fold visits it last.
	hall, loft := mustB("2000000000c51b00"), mustB("2100000000c51b00")
	report := func(node []byte, uri string, tag string, val ...byte) {
		e.cacheTLVs(e.node(node), []TLV{{Tag: tag, Val: val}}, uri, ClassData, "", "", "")
	}
	report(loft, "h/7654321/hvac/mon", "0452", 0, 80)
	report(loft, "h/7654321/c/2/act", "4080", 80)
	old := now
	now = now.Add(time.Minute)
	report(hall, "h/7654321/hvac/mon", "0452", 0, 30)
	report(hall, "h/7654321/c/1/act", "4080", 30)

	s := e.Snapshot()
	if b := s.Boiler; !isPtr(b.ModulationPct, 80) || b.CircuitDemandPct != 80 || !isTime(b.ReportAt, old) || !isTime(b.CircuitDemandAt, old) {
		t.Errorf("single view: modulation %v at %v, demand %d at %v, want the values of loft, 80, at %v", b.ModulationPct, b.ReportAt, b.CircuitDemandPct, b.CircuitDemandAt, old)
	}
	if len(s.Circuits) != 2 {
		t.Fatalf("%d circuits, want 2", len(s.Circuits))
	}
	for i, want := range []time.Time{now, old} {
		if b := s.Circuits[i].Boiler; !isTime(b.ReportAt, want) || !isTime(b.CircuitDemandAt, want) {
			t.Errorf("circuit %d: ReportAt %v, CircuitDemandAt %v, want %v", s.Circuits[i].ID, b.ReportAt, b.CircuitDemandAt, want)
		}
	}
}

// TestBoilerTimesAfterRestore: a restored node shows the stored report time, so
// the restored values have their true age. The stored state holds no circuit
// demand, so its time stays null until a report.
func TestBoilerTimesAfterRestore(t *testing.T) {
	e := NewEmu(twoBoilerInstall(t).EmuConfig(), nil)
	stored := time.Date(2026, 1, 5, 3, 0, 0, 0, time.UTC)
	if _, ok := e.RestoreHVACMon(HVACMonNode{Node: "2000000000c51b00", At: stored, Tags: map[string]string{"0452": "0032", "4080": "28"}}); !ok {
		t.Fatal("restore refused")
	}
	b := e.Snapshot().Boiler
	if !isTime(b.ReportAt, stored) || !isPtr(b.ModulationPct, 50) {
		t.Errorf("after the restore: ReportAt %v, modulation %v, want %v and 50", b.ReportAt, b.ModulationPct, stored)
	}
	if b.CircuitDemandAt != nil || b.CircuitDemandPct != 0 {
		t.Errorf("after the restore: CircuitDemandAt %v, demand %d, want null and 0", b.CircuitDemandAt, b.CircuitDemandPct)
	}
}
