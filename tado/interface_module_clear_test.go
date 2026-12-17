package tado

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// noBoilerInstall is a plant without a boiler connection: the wall thermostat
// measures the room of a valve and drives nothing. thermostatInZone false
// leaves the thermostat out of every zone.
func noBoilerInstall(t *testing.T, thermostatInZone bool) *Install {
	t.Helper()
	members := "[RU0000000001, VA0000000001]"
	if !thermostatInZone {
		members = "[VA0000000001]"
	}
	in, err := Parse([]byte(`
version: 1
home_id: 7654321
network_key: "000102030405060708090a0b0c0d0e0f"
coordinator:
  eui: "1000000000c51b00"
  serial: IB0000000001
devices:
  - {kind: thermostat, eui: "2000000000c51b00", serial: RU0000000001, label: hall}
  - {kind: valve, eui: "3000000000c51b00", serial: VA0000000001, label: study}
zones:
  - {number: 4, name: study, kind: heating, members: ` + members + `}
`))
	if err != nil {
		t.Fatal(err)
	}
	noBoiler := true
	in.Options.NoBoiler = &noBoiler
	in.Options.UTCOffsetMin = cfgPtr(120)
	return in
}

// relayThermostat is an emulator whose wall thermostat reported the relay id 1.
func relayThermostat(t *testing.T, in *Install) (*EmuState, *Device, []byte) {
	t.Helper()
	dev, err := in.Resolve("RU0000000001")
	if err != nil {
		t.Fatal(err)
	}
	e := NewEmu(in.EmuConfig(), nil)
	e.OnFrame(moduleReport(t, in, dev.WireEUI(), 1, 0x8101))
	drainQueue(t, e, dev.WireEUI())
	if st := e.InterfaceModuleState(dev); st.Module == nil || *st.Module != 1 {
		t.Fatalf("state = %+v, want the relay id 1 learned", st)
	}
	return e, dev, dev.WireEUI()
}

// The thermostat drops the id only on a complete d/config 2.05 without 015d:
// the 2.05 wipes its config store first. The document must keep 015c and a zone
// record with a nonzero zone id, or the firmware's default builder writes 015d=0
// back, which is the relay on this hardware (PROTOCOL.md).
func TestClearedModuleServesTheDocumentWithout015d(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	stale := append([]byte(nil), e.cfgDoc[hexEUI(ru)].etag...)

	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	if st := e.InterfaceModuleState(dev); st.Module != nil || !st.Cleared || st.Family != "none" || deref(st.Source) != sourceOperator {
		t.Errorf("state = %+v, want no id, cleared by the operator", st)
	}
	if got := servedModules(e, ru); len(got) != 0 {
		t.Errorf("served 015d = %v, want none", got)
	}
	if _, rereads := rereadQueue(e, ru); rereads != 1 {
		t.Errorf("re-read triggers = %d, want one for the new document", rereads)
	}
	got := configGETWith(t, in, e, ru, 0x8102, 0, stale)
	if got.Code != "2.05" {
		t.Fatalf("GET with the old ETag = %s, want the 2.05 that wipes the id", got.Code)
	}
	tlvs := parseTLVList(got.Payload)
	if _, ok := tlvU16(tlvs, interfaceModuleTag); ok {
		t.Error("the document carries 015d")
	}
	if !hasTag(tlvs, "015c") || !zoneRecordSet(tlvs) {
		t.Errorf("document %x: want 015c and a nonzero 015e zone id", got.Payload)
	}
	if !e.TakeInterfaceModuleLearned() {
		t.Error("the clear is not marked for the owner to persist")
	}
}

func hasTag(tlvs []TLV, tag string) bool {
	for _, tlv := range tlvs {
		if tlv.Tag == tag {
			return true
		}
	}
	return false
}

// Until the thermostat reads the new document it reports the old id. A cleared
// id is never learned again: the report queues the re-read trigger.
func TestClearedModuleIsNotLearnedFromAReport(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru)

	e.OnFrame(moduleReport(t, in, ru, 1, 0x8103))
	if st := e.InterfaceModuleState(dev); st.Module != nil || !st.Cleared {
		t.Errorf("state after a report of 1 = %+v, want still cleared", st)
	}
	if got := servedModules(e, ru); len(got) != 0 {
		t.Errorf("served 015d = %v, want none", got)
	}
	if _, rereads := rereadQueue(e, ru); rereads != 1 {
		t.Errorf("re-read triggers = %d, want one after the report", rereads)
	}
	if v, ok := e.ExportDesiredState().InterfaceModule[hexEUI(ru)]; !ok || v != clearedModule {
		t.Errorf("exported id = %d (%t), want the cleared mark", v, ok)
	}
}

func TestClearModuleRefusals(t *testing.T) {
	one, other := uint16(1), uint16(71)
	t.Run("a plant with a boiler", func(t *testing.T) {
		in := synthInstall(t)
		e, dev, _ := relayThermostat(t, in)
		if err := e.ClearInterfaceModule(dev, &one); err == nil || !strings.Contains(err.Error(), "no_boiler") {
			t.Errorf("err = %v, want a refusal that names no_boiler", err)
		}
	})
	t.Run("another held id", func(t *testing.T) {
		in := noBoilerInstall(t, true)
		e, dev, _ := relayThermostat(t, in)
		var held *InterfaceModuleHeldError
		if err := e.ClearInterfaceModule(dev, &other); !errors.As(err, &held) {
			t.Errorf("err = %v, want the held id error", err)
		}
		if err := e.ClearInterfaceModule(dev, nil); !errors.As(err, &held) {
			t.Errorf("no current: err = %v, want the held id error", err)
		}
	})
	t.Run("a thermostat in no zone", func(t *testing.T) {
		in := noBoilerInstall(t, false)
		e, dev, ru := relayThermostat(t, in)
		if err := e.ClearInterfaceModule(dev, &one); err == nil || !strings.Contains(err.Error(), "zone") {
			t.Errorf("err = %v, want a refusal that names the zone", err)
		}
		if got := servedModules(e, ru); len(got) != 1 || got[0] != "0001" {
			t.Errorf("served 015d = %v after the refusal, want 0001", got)
		}
	})
	t.Run("a valve", func(t *testing.T) {
		in := noBoilerInstall(t, true)
		e := NewEmu(in.EmuConfig(), nil)
		valve, err := in.Resolve("VA0000000001")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.ClearInterfaceModule(valve, nil); err == nil {
			t.Error("a valve took the clear")
		}
	})
}

// The operator sets an id again with the PUT of the route: it ends the clear.
func TestSetModuleAfterAClear(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	if err := e.SetInterfaceModule(dev, 71, nil); err != nil {
		t.Fatal(err)
	}
	if st := e.InterfaceModuleState(dev); st.Module == nil || *st.Module != 71 || st.Cleared {
		t.Errorf("state = %+v, want 71 held", st)
	}
	if got := servedModules(e, ru); len(got) != 1 || got[0] != "0047" {
		t.Errorf("served 015d = %v, want 0047", got)
	}
}

// A restart keeps the clear: the stored state holds the cleared mark, and the
// document without 015d stays served.
func TestClearedModuleSurvivesARestore(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	state := e.ExportDesiredState()

	restarted := NewEmu(in.EmuConfig(), nil)
	if err := restarted.RestoreDesiredState(state); err != nil {
		t.Fatal(err)
	}
	if st := restarted.InterfaceModuleState(dev); st.Module != nil || !st.Cleared {
		t.Errorf("state after the restore = %+v, want cleared", st)
	}
	if _, held := restarted.cfgDoc[hexEUI(ru)]; !held {
		t.Fatal("the restore dropped the document")
	}
	if got := servedModules(restarted, ru); len(got) != 0 {
		t.Errorf("served 015d after the restore = %v, want none", got)
	}
	if issues := restarted.InterfaceModuleIssues(); len(issues) != 0 {
		t.Errorf("issues after the restore = %+v, want none", issues)
	}
	restarted.OnFrame(moduleReport(t, in, ru, 1, 0x8104))
	if st := restarted.InterfaceModuleState(dev); !st.Cleared {
		t.Errorf("state after a report = %+v, want still cleared", st)
	}
}

// zoneRecordSet reports a 015e record with a nonzero zone id.
func zoneRecordSet(tlvs []TLV) bool {
	for _, tlv := range tlvs {
		if tlv.Tag == "015e" && len(tlv.Val) == 2 && tlv.Val[1] != 0 {
			return true
		}
	}
	return false
}

// installWithoutThermostat is noBoilerInstall with the thermostat removed.
func installWithoutThermostat(t *testing.T) *Install {
	t.Helper()
	in := noBoilerInstall(t, false)
	in.Devices = slices.DeleteFunc(in.Devices, func(d Device) bool { return d.Kind == KindThermostat })
	return in
}

// A thermostat whose id is cleared and that leaves every zone, or is removed
// and declared again in no zone, gets no 2.05 without a zone record: its
// firmware would write 015d=0 back, the relay. An ETag GET keeps its store.
func TestClearedModuleInNoZoneKeepsItsStore(t *testing.T) {
	for name, steps := range map[string][]func(*testing.T) *Install{
		"leaves every zone":       {func(t *testing.T) *Install { return noBoilerInstall(t, false) }},
		"declared again, no zone": {installWithoutThermostat, func(t *testing.T) *Install { return noBoilerInstall(t, false) }},
	} {
		t.Run(name, func(t *testing.T) {
			in := noBoilerInstall(t, true)
			e, dev, ru := relayThermostat(t, in)
			stale := append([]byte(nil), e.cfgDoc[hexEUI(ru)].etag...)
			one := uint16(1)
			if err := e.ClearInterfaceModule(dev, &one); err != nil {
				t.Fatal(err)
			}
			for _, step := range steps {
				next := step(t)
				if _, _, err := e.SetInstall(next); err != nil {
					t.Fatal(err)
				}
				in = next
			}
			got := configGETWith(t, in, e, ru, 0x8201, 0, stale)
			if got.Code == "2.05" && !zoneRecordSet(parseTLVList(got.Payload)) {
				t.Errorf("GET = 2.05 with no zone record %x: the firmware writes the relay id back", got.Payload)
			}
			if _, ok := tlvU16(parseTLVList(got.Payload), interfaceModuleTag); ok {
				t.Error("the answer carries 015d")
			}
		})
	}
}

// A stored 0 marks a cleared id only for a thermostat. On any other key it is a
// refused id, dropped at restore.
func TestStoredZeroOnAValveIsDropped(t *testing.T) {
	in := noBoilerInstall(t, true)
	valve, err := in.Resolve("VA0000000001")
	if err != nil {
		t.Fatal(err)
	}
	e := NewEmu(in.EmuConfig(), nil)
	state := e.ExportDesiredState()
	state.InterfaceModule[hexEUI(valve.WireEUI())] = clearedModule
	if err := e.RestoreDesiredState(state); err != nil {
		t.Fatal(err)
	}
	if st := e.InterfaceModuleState(valve); st.Cleared {
		t.Error("a valve restored as cleared")
	}
	if _, ok := e.ExportDesiredState().InterfaceModule[hexEUI(valve.WireEUI())]; ok {
		t.Error("the export kept the 0 of the valve")
	}
}

func TestClearedModuleIsNotUnknown(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, _ := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	if got := e.UnknownInterfaceModules(); len(got) != 0 {
		t.Errorf("unknown = %v, want none: a cleared id is not waiting for a report", got)
	}
}
