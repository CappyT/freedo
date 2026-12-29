package tado

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// thermostatConfigGET is the wall thermostat's conditional d/config GET with etag.
func thermostatConfigGET(t *testing.T, in *Install, e *EmuState, dev []byte, mid uint16, etag []byte) *CoAPMessage {
	t.Helper()
	raw := synthDeviceUplink(t, in, dev, CoAPReq{
		Type: "CON", Code: "0.01", MID: mid, Token: []byte{0x24},
		Path:    []string{"d", "RU0000000001", "config"},
		Options: []CoAPOption{{Num: 4, Val: etag}},
	})
	return synthAnswer(t, in, e.OnFrame(raw), mid)
}

// TestThermostatCalibOffsetServed: the wall thermostat drops the document a
// d/config write carries, so a calibOffset write goes into the document it is
// served under a new ETag. The queue gets one empty PUT d/config, the trigger
// that makes the device GET at once, and no second one while it waits. The
// GET with the old ETag gets 2.05 carrying 0140, and the document survives a
// restart. A write that moves any other tag, and the d/dbg2 path, stay refused.
func TestThermostatCalibOffsetServed(t *testing.T) {
	in := synthInstall(t)
	ru, _ := synthDevices(t, in)
	key := hexEUI(ru)
	e := NewEmu(in.EmuConfig(), nil)
	e.OnFrame(moduleReport(t, in, ru, 71, 0x7601))
	drainQueue(t, e, ru)
	old := append([]byte(nil), e.cfgDoc[key].etag...)
	if len(old) == 0 {
		t.Fatal("no thermostat document after the module report")
	}
	if !e.ServesConfigOnRead(key) {
		t.Fatal("the wall thermostat does not read as served on its own read")
	}

	centi := -150
	if err := e.EnqueueConfig(key, 1, ConfigWrite{CalibOffset: &centi}); err != nil {
		t.Fatalf("calibOffset write to the wall thermostat: %v", err)
	}
	served := e.cfgDoc[key]
	if bytes.Equal(served.etag, old) {
		t.Fatal("the calibOffset write left the ETag")
	}
	if n := e.Pending(key); n != 1 || !e.ConfigRereadQueued(key) {
		t.Fatalf("pending=%d reread=%v, want the one re-read trigger", n, e.ConfigRereadQueued(key))
	}
	trigger := headRequest(t, e, ru)
	if trigger.Code != "0.03" || trigger.URI() != "d/config" || len(trigger.Payload) != 0 {
		t.Errorf("trigger = %s %s %x, want an empty PUT d/config", trigger.Code, trigger.URI(), trigger.Payload)
	}
	if _, ok := trigger.Option(27); ok {
		t.Error("the trigger carries Block1: its last block would get 5.01")
	}
	second := -120
	if err := e.EnqueueConfig(key, 1, ConfigWrite{CalibOffset: &second}); err != nil {
		t.Fatal(err)
	}
	if err := e.EnqueueConfig(key, 1, ConfigWrite{CalibOffset: &centi}); err != nil {
		t.Fatal(err)
	}
	if n := e.Pending(key); n != 1 {
		t.Errorf("pending=%d after two more writes, want the one waiting trigger", n)
	}
	if got := e.cfgDoc[key]; !bytes.Equal(got.body, served.body) {
		t.Error("the document differs after the offset came back to -150")
	}
	served = e.cfgDoc[key]
	answerQueued(t, e, ru, "2.04")
	if n := e.Pending(key); n != 0 {
		t.Errorf("pending=%d after the 2.04, want none", n)
	}

	m := thermostatConfigGET(t, in, e, ru, 0x7602, old)
	if m.Code != "2.05" {
		t.Fatalf("conditional GET with the old ETag = %s, want 2.05", m.Code)
	}
	if et, ok := m.Option(4); !ok || !bytes.Equal(et.Val, served.etag) {
		t.Errorf("2.05 ETag option = %x, want %x", et.Val, served.etag)
	}
	var calib string
	for _, tlv := range parseTLVList(m.Payload) {
		switch tlv.Tag {
		case "0140":
			calib = hex.EncodeToString(tlv.Val)
		case configEtagTag:
			t.Error("the 2.05 body carries 015a")
		}
	}
	if calib != "ff6a" {
		t.Errorf("2.05 body 0140 = %q, want ff6a (-150)", calib)
	}
	if m := thermostatConfigGET(t, in, e, ru, 0x7603, served.etag); m.Code != "2.03" {
		t.Errorf("conditional GET with the new ETag = %s, want 2.03", m.Code)
	}

	// The same offset again moves nothing.
	if err := e.EnqueueConfig(key, 1, ConfigWrite{CalibOffset: &centi}); err != nil {
		t.Fatal(err)
	}
	if got := e.cfgDoc[key]; !bytes.Equal(got.body, served.body) || !bytes.Equal(got.etag, served.etag) {
		t.Error("an unchanged calibOffset write moved the document")
	}

	// A write that moves another tag is refused whole and leaves the document.
	off, other := 90, 30
	for name, w := range map[string]ConfigWrite{
		"utc offset":          {UTCOffsetMin: &off},
		"offset with another": {CalibOffset: &other, UTCOffsetMin: &off},
		"resend":              {Resend: true},
		"etag":                {Etag: []byte{1, 2, 3, 4, 5, 6, 7, 8}},
	} {
		if err := e.EnqueueConfig(key, 1, w); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got := e.cfgDoc[key]; !bytes.Equal(got.body, served.body) || !bytes.Equal(got.etag, served.etag) {
			t.Errorf("%s: the refused write moved the document", name)
		}
	}
	if err := e.EnqueueCalibOffsetDbg2(key, 1, centi); err == nil {
		t.Error("the d/dbg2 offset write to the wall thermostat was accepted")
	}
	if n := e.Pending(key); n != 0 {
		t.Errorf("pending=%d after the refused writes, want none", n)
	}

	restarted := NewEmu(in.EmuConfig(), nil)
	if err := restarted.RestoreDesiredState(e.ExportDesiredState()); err != nil {
		t.Fatal(err)
	}
	if got := restarted.cfgDoc[key]; !bytes.Equal(got.body, served.body) || !bytes.Equal(got.etag, served.etag) {
		t.Error("the served document differs after a restart")
	}
	if m := thermostatConfigGET(t, in, restarted, ru, 0x7604, old); m.Code != "2.05" || !bytes.Contains(m.Payload, mustHex("014002ff6a")) {
		t.Errorf("after a restart, conditional GET with the old ETag = %s %x, want 2.05 with 0140=ff6a", m.Code, m.Payload)
	}
}

// TestThermostatConfigWriteNeedsDocument: a wall thermostat whose interface
// module id is not known is served no document, so a calibOffset write has
// nothing to go into and is refused.
func TestThermostatConfigWriteNeedsDocument(t *testing.T) {
	in := synthInstall(t)
	ru, _ := synthDevices(t, in)
	e := NewEmu(in.EmuConfig(), nil)
	centi := -150
	if err := e.EnqueueConfig(hexEUI(ru), 1, ConfigWrite{CalibOffset: &centi}); err == nil {
		t.Error("a write to a thermostat with no served document was accepted")
	}
	if _, ok := e.cfgDoc[hexEUI(ru)]; ok {
		t.Error("the refused write created a document")
	}
}

func TestThermostatNotificationOptIn(t *testing.T) {
	for name, install := range map[string]func(*testing.T) *Install{
		"without boiler": func(t *testing.T) *Install { return noBoilerInstall(t, true) },
	} {
		t.Run(name, func(t *testing.T) {
			in := install(t)
			ru, va := synthDevices(t, in)
			key, valveKey := hexEUI(ru), hexEUI(va)
			e := NewEmu(in.EmuConfig(), nil)
			if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err == nil {
				t.Fatal("notification accepted before module id was known")
			}
			e.OnFrame(moduleReport(t, in, ru, 71, 0x7601))
			drainQueue(t, e, ru)
			dev, err := in.Resolve(key)
			if err != nil {
				t.Fatal(err)
			}
			module := uint16(71)
			if err := e.ClearInterfaceModule(dev, &module); err != nil {
				t.Fatal(err)
			}
			drainQueue(t, e, ru)
			old := e.cfgDoc[key]
			if doc := parseTLVList(old.body); hasTag(doc, interfaceModuleTag) || !zoneRecordSet(doc) {
				t.Fatal("cleared configuration must omit the interface id and retain a room record")
			}
			valve := e.cfgDoc[valveKey]
			if got, err := e.DisplaySettings(key); err != nil || got.Notification || got.Orientation != "" {
				t.Fatalf("default display = %+v, %v", got, err)
			}
			if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err != nil {
				t.Fatal(err)
			}
			enabled := e.cfgDoc[key]
			if bytes.Equal(old.etag, enabled.etag) || e.Pending(key) != 1 || !e.ConfigRereadQueued(key) {
				t.Fatal("enable did not change the ETag and queue one reread")
			}
			trigger := headRequest(t, e, ru)
			if trigger.Code != "0.03" || trigger.URI() != "d/config" || len(trigger.Payload) != 0 {
				t.Fatalf("unexpected reread trigger: %s %s %x", trigger.Code, trigger.URI(), trigger.Payload)
			}
			strip := func(s cfgSnapshot) []byte {
				return encodeTLVs(withoutTag(withoutConfigETag(parseTLVList(s.body)), changeNotifyTag))
			}
			if !bytes.Equal(strip(old), strip(enabled)) {
				t.Fatal("enable changed another configuration field")
			}
			if doc := parseTLVList(enabled.body); hasTag(doc, interfaceModuleTag) || !zoneRecordSet(doc) {
				t.Fatal("enable changed the cleared interface or room record")
			}
			if got, _ := tlvU16(parseTLVList(enabled.body), changeNotifyTag); got != 0x0200 {
				t.Fatalf("enabled state bits = %04x", got)
			}
			answer := thermostatConfigGET(t, in, e, ru, 0x7602, old.etag)
			if answer.Code != "2.05" || !bytes.Contains(answer.Payload, mustHex("0158020200")) {
				t.Fatalf("old ETag received %s %x", answer.Code, answer.Payload)
			}
			if got := e.cfgDoc[valveKey]; !bytes.Equal(got.body, valve.body) || e.Pending(valveKey) != 0 {
				t.Fatal("enable changed or queued the valve")
			}
			restarted := NewEmu(in.EmuConfig(), nil)
			if err := restarted.RestoreDesiredState(e.ExportDesiredState()); err != nil {
				t.Fatal(err)
			}
			if got := restarted.cfgDoc[key]; !bytes.Equal(got.body, enabled.body) {
				t.Fatal("enabled configuration did not survive restart")
			}
			if _, _, err := restarted.SetInstall(in); err != nil {
				t.Fatal(err)
			}
			if got := restarted.cfgDoc[key]; !bytes.Equal(got.body, enabled.body) {
				t.Fatal("enabled configuration did not survive installation reload")
			}
			drainQueue(t, restarted, ru)
			if err := restarted.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(false)}); err != nil {
				t.Fatal(err)
			}
			disabled := restarted.cfgDoc[key]
			if got, _ := tlvU16(parseTLVList(disabled.body), changeNotifyTag); got != 0 || !bytes.Equal(strip(old), strip(disabled)) {
				t.Fatalf("disabled configuration changed unrelated fields: %04x", got)
			}
			if restarted.Pending(key) != 1 {
				t.Fatal("disable did not queue a reread")
			}
			again := NewEmu(in.EmuConfig(), nil)
			if err := again.RestoreDesiredState(restarted.ExportDesiredState()); err != nil {
				t.Fatal(err)
			}
			if got, err := again.DisplaySettings(key); err != nil || got.Notification {
				t.Fatalf("disabled setting after restart: %+v, %v", got, err)
			}
		})
	}
}

func TestThermostatNotificationDoesNotEnableSensorWrites(t *testing.T) {
	in := electedInstall(t, "  - {number: 1, name: room, kind: heating, members: [SU0000000001]}\n", "")
	e := NewEmu(in.EmuConfig(), nil)
	sensor, err := in.Resolve("SU0000000001")
	if err != nil {
		t.Fatal(err)
	}
	key := hexEUI(sensor.WireEUI())
	e.DropQueue(key)
	before := e.cfgDoc[key]
	bits := uint16(0)
	if err := e.EnqueueConfig(key, 0, ConfigWrite{ChangeNotify: &bits}); err == nil {
		t.Fatal("sensor accepted a notification write")
	}
	if got := e.cfgDoc[key]; !bytes.Equal(got.body, before.body) || e.Pending(key) != 0 {
		t.Fatal("refused sensor write changed the document or queue")
	}
}

func TestThermostatNotificationIsolation(t *testing.T) {
	in := twoBoilerInstall(t)
	noBoiler := true
	in.Options.NoBoiler = &noBoiler
	e := NewEmu(in.EmuConfig(), nil)
	ru1, ru2 := mustHex("2000000000c51b00"), mustHex("2100000000c51b00")
	e.OnFrame(moduleReport(t, in, ru1, 71, 0x7610))
	e.OnFrame(moduleReport(t, in, ru2, 71, 0x7611))
	for _, wire := range [][]byte{ru1, ru2} {
		dev, err := in.Resolve(hexEUI(wire))
		if err != nil {
			t.Fatal(err)
		}
		module := uint16(71)
		if err := e.ClearInterfaceModule(dev, &module); err != nil {
			t.Fatal(err)
		}
	}
	drainQueue(t, e, ru1)
	drainQueue(t, e, ru2)
	other := e.cfgDoc[hexEUI(ru2)]
	// Other 0158 bits must survive the experimental switch.
	bits := uint16(0x0441)
	if err := e.EnqueueConfig(hexEUI(ru1), 0, ConfigWrite{ChangeNotify: &bits}); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru1)
	for _, step := range []struct {
		on   bool
		want uint16
	}{{true, 0x0641}, {false, 0x0441}} {
		if err := e.EnqueueDisplaySettings(hexEUI(ru1), 0, DisplaySettingsWrite{Notification: &step.on}); err != nil {
			t.Fatal(err)
		}
		if got, _ := tlvU16(parseTLVList(e.cfgDoc[hexEUI(ru1)].body), changeNotifyTag); got != step.want {
			t.Errorf("on=%v bits=%04x want %04x", step.on, got, step.want)
		}
	}
	if got := e.cfgDoc[hexEUI(ru2)]; !bytes.Equal(got.body, other.body) || e.Pending(hexEUI(ru2)) != 0 {
		t.Fatal("the other thermostat changed")
	}
	offset := 90
	if err := e.EnqueueConfig(hexEUI(ru1), 0, ConfigWrite{ChangeNotify: &bits, UTCOffsetMin: &offset}); err == nil {
		t.Fatal("notification write with an unrelated field was accepted")
	}
	if err := e.EnqueueDisplaySettings(hexEUI(ru1), 0, DisplaySettingsWrite{Orientation: strPtr(OrientationVertical)}); err == nil {
		t.Fatal("thermostat accepted valve orientation")
	}
	if err := e.EnqueueDisplaySettings(hexEUI(ru1), 0, DisplaySettingsWrite{Notification: boolPtr(true), Via: OffsetModeDbg2}); err == nil {
		t.Fatal("thermostat accepted dbg2")
	}
}

// TestThermostatNotificationKeepsTheModule: with a boiler the re-read document
// still carries the held interface module id, so the thermostat keeps its
// boiler interface.
func TestThermostatNotificationKeepsTheModule(t *testing.T) {
	in := noBoilerInstall(t, true)
	in.Options.NoBoiler = nil
	ru, _ := synthDevices(t, in)
	key := hexEUI(ru)
	e := NewEmu(in.EmuConfig(), nil)
	if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err == nil {
		t.Fatal("notification accepted before the module id was known")
	}
	e.OnFrame(moduleReport(t, in, ru, 71, 0x7620))
	drainQueue(t, e, ru)
	for i, step := range []struct {
		on   bool
		want uint16
	}{{true, 0x0200}, {false, 0}} {
		old := e.cfgDoc[key]
		if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: &step.on}); err != nil {
			t.Fatal(err)
		}
		if !e.ConfigRereadQueued(key) {
			t.Fatalf("on=%v queued no reread", step.on)
		}
		drainQueue(t, e, ru)
		answer := thermostatConfigGET(t, in, e, ru, uint16(0x7621+i), old.etag)
		doc := parseTLVList(answer.Payload)
		if module, ok := tlvU16(doc, interfaceModuleTag); answer.Code != "2.05" || !ok || module != 71 || !zoneRecordSet(doc) {
			t.Fatalf("on=%v answer %s %x, want the module id 71 and a room record", step.on, answer.Code, answer.Payload)
		}
		if got, _ := tlvU16(doc, changeNotifyTag); got != step.want {
			t.Fatalf("on=%v state bits = %04x, want %04x", step.on, got, step.want)
		}
	}
}

func TestThermostatNotificationRequiresSafeDocument(t *testing.T) {
	for _, invalid := range []string{"missing home", "missing room", "interface id", "missing interface id"} {
		t.Run(invalid, func(t *testing.T) {
			in := noBoilerInstall(t, true)
			e, dev, ru := relayThermostat(t, in)
			one := uint16(1)
			if invalid != "missing interface id" {
				if err := e.ClearInterfaceModule(dev, &one); err != nil {
					t.Fatal(err)
				}
			}
			drainQueue(t, e, ru)
			key := hexEUI(ru)
			doc := e.cfgDoc[key]
			tlvs := parseTLVList(doc.body)
			switch invalid {
			case "missing home":
				tlvs = withoutTag(tlvs, "015c")
			case "missing room":
				tlvs = withoutTag(tlvs, "015e")
			case "missing interface id":
				tlvs = withoutTag(tlvs, interfaceModuleTag)
			case "interface id":
				tlvs = append(tlvs, TLV{Tag: interfaceModuleTag, Val: []byte{0, 1}})
			}
			doc.body = encodeTLVs(tlvs)
			e.cfgDoc[key] = doc
			if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err == nil {
				t.Fatal("notification accepted an unsafe document")
			}
			if !bytes.Equal(e.cfgDoc[key].body, doc.body) || e.ConfigRereadQueued(key) {
				t.Fatal("refusal changed the document or queued a reread")
			}
		})
	}
}

// TestThermostatNotificationSurvivesModuleAndBoiler: the operator's choice
// stays when an interface module id is set or a boiler is declared, and the
// document then carries the new id.
func TestThermostatNotificationSurvivesModuleAndBoiler(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	key := hexEUI(ru)
	if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru)
	next := *in
	next.Options.NoBoiler = nil
	if _, _, err := e.SetInstall(&next); err != nil {
		t.Fatal(err)
	}
	if err := e.SetInterfaceModule(dev, 71, nil); err != nil {
		t.Fatal(err)
	}
	if !e.ConfigRereadQueued(key) {
		t.Fatal("the new module id queued no reread")
	}
	restarted := NewEmu(next.EmuConfig(), nil)
	if err := restarted.RestoreDesiredState(e.ExportDesiredState()); err != nil {
		t.Fatal(err)
	}
	for name, emu := range map[string]*EmuState{"live": e, "restarted": restarted} {
		doc := parseTLVList(emu.cfgDoc[key].body)
		if module, ok := tlvU16(doc, interfaceModuleTag); !ok || module != 71 {
			t.Errorf("%s: module = %d, %t, want 71", name, module, ok)
		}
		if got, err := emu.DisplaySettings(key); err != nil || !got.Notification {
			t.Errorf("%s: display = %+v, %v, want the notification on", name, got, err)
		}
	}
}

// TestThermostatNotificationResetsWithoutRoom: a thermostat that holds an id
// and leaves its room gets the captured value back, since the switch no longer
// reaches it.
func TestThermostatNotificationResetsWithoutRoom(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, _, ru := relayThermostat(t, in)
	key := hexEUI(ru)
	if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru)
	if _, _, err := e.SetInstall(noBoilerInstall(t, false)); err != nil {
		t.Fatal(err)
	}
	doc := parseTLVList(e.cfgDoc[key].body)
	module, _ := tlvU16(doc, interfaceModuleTag)
	if got, _ := tlvU16(doc, changeNotifyTag); got != 0 || module != 1 || !e.ConfigRereadQueued(key) {
		t.Fatalf("state bits = %04x, module = %d, want 0000 and 1 with a reread", got, module)
	}
}

func TestThermostatNotificationNoRoomAvoidsUnsafeReread(t *testing.T) {
	in := noBoilerInstall(t, true)
	e, dev, ru := relayThermostat(t, in)
	one := uint16(1)
	if err := e.ClearInterfaceModule(dev, &one); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru)
	key := hexEUI(ru)
	if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	drainQueue(t, e, ru)
	previous := e.cfgDoc[key]
	next := noBoilerInstall(t, false)
	noBoiler := false
	next.Options.NoBoiler = &noBoiler
	if _, _, err := e.SetInstall(next); err != nil {
		t.Fatal(err)
	}
	if got := e.cfgDoc[key]; !bytes.Equal(got.body, previous.body) || e.ConfigRereadQueued(key) {
		t.Fatal("a thermostat without a room received a changed document or unsafe reread")
	}
	if err := e.EnqueueDisplaySettings(key, 0, DisplaySettingsWrite{Notification: boolPtr(true)}); err == nil {
		t.Fatal("notification accepted for a thermostat without a room")
	}
}
