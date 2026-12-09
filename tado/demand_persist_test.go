package tado

import (
	"testing"
	"time"
)

// cpePush is the z/cpe push of the hall thermostat to the bedroom valve.
func cpePush(t *testing.T, e *EmuState, mid uint16, pct byte) {
	t.Helper()
	e.OnFrame(zoneUplink(t, mustHex(capHall), mustHex(capBedroom), CoAPReq{
		Type: "CON", Code: "0.03", MID: mid, Token: []byte{byte(mid)},
		Path: []string{"z", "cpe"}, Query: []string{"lid=10"},
		Payload: TLV{Tag: "4160", Val: []byte{pct}}.Encode(),
	}))
}

func circuitAct(t *testing.T, e *EmuState, demand, active byte) {
	t.Helper()
	e.OnFrame(uplinkFrame(t, mustHex(capHall), "0.03",
		[]string{"h", "7654321", "c", "1", "act"}, nil,
		concat(TLV{Tag: "4080", Val: []byte{demand}}.Encode(), TLV{Tag: "2090", Val: []byte{active}}.Encode())))
}

// TestDemandChainSurvivesRestore: a steady heat percent and circuit demand,
// which the thermostat does not send again, come back after a restart.
func TestDemandChainSurvivesRestore(t *testing.T) {
	before := demandEmu(t)
	cpePush(t, before, 0x3a01, 100)
	circuitAct(t, before, 100, 1)
	saved := before.ExportDemandChain()

	after := demandEmu(t)
	for _, r := range saved {
		if _, ok := after.RestoreDemandChain(r); !ok {
			t.Fatalf("report %+v dropped", r)
		}
	}
	if z := zoneOf(t, after, 10); z.HeatPct != 100 || z.Source != "a205" || z.UpdatedUnix == 0 {
		t.Errorf("zone 10 = %+v, want heat 100 from a205 with its report time", z)
	}
	if c := circuitOf(t, after, 1); c.DemandPct != 100 || !c.HeatActive {
		t.Errorf("circuit 1 = %+v, want demand 100 and heat active", c)
	}
	if _, ok := after.demandSince(); !ok {
		t.Error("a restored demand above 0 left the demand clock stopped")
	}
}

// TestDemandChainRestoreKeepsFreshReport: a report that arrives before the
// restore wins over the stored value.
func TestDemandChainRestoreKeepsFreshReport(t *testing.T) {
	before := demandEmu(t)
	cpePush(t, before, 0x3a01, 100)
	saved := before.ExportDemandChain()

	after := demandEmu(t)
	cpePush(t, after, 0x3a02, 40)
	for _, r := range saved {
		after.RestoreDemandChain(r)
	}
	if z := zoneOf(t, after, 10); z.HeatPct != 40 {
		t.Errorf("zone 10 heat = %d, want the fresh 40 and not the stored 100", z.HeatPct)
	}
}

// TestDemandChainRestoreDropsUndeclared: a zone or a circuit the installation
// no longer declares is not restored.
func TestDemandChainRestoreDropsUndeclared(t *testing.T) {
	e := demandEmu(t)
	for _, r := range []DemandChainReport{
		{ID: 99, Source: "a205", At: time.Unix(1, 0), Tags: map[string]string{"4160": "64"}},
		{Circuit: true, ID: 9, Source: "a205", At: time.Unix(1, 0), Tags: map[string]string{"4080": "64"}},
	} {
		if _, ok := e.RestoreDemandChain(r); ok {
			t.Errorf("report %+v restored, want it dropped", r)
		}
	}
	if e.zoneRep[99] != nil || e.circuitRep[9] != nil {
		t.Error("an undeclared report reached the demand chain")
	}
}
