package tado

import (
	"bytes"
	"testing"
)

// TestZoneMeasureServedUnderBothPathForms: the zone document names /z1 and
// /z10 (tag 6040), and a device that still holds /z01 keeps its answer. A GET
// of z01, z1 or z10 with Observe 0 registers the zone it names, and the
// d/config ETag of the thermostat hashes the endpoints, so the thermostat
// reloads its observe slots after an update that changes their form.
func TestZoneMeasureServedUnderBothPathForms(t *testing.T) {
	in := fixtureInstall(t)
	in.Options.ZoneOwners = map[int]string{1: ZoneOwnerCoordinator, 10: ZoneOwnerCoordinator}
	e := NewEmu(in.EmuConfig(), nil)
	ru, err := in.Resolve("RU1000000001")
	if err != nil {
		t.Fatal(err)
	}
	for zone, want := range map[int]string{1: "/z1", 10: "/z10"} {
		doc, err := BuildZoneConfigDocument(in, zone)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(doc.Body, zoneConfigTestTLV(0x6040, []byte("coap://[fe80:0:0:0:21b:c507:face:a109]"+want))) {
			t.Errorf("zone %d: tag 6040 of the zone document is not %s: %x", zone, want, doc.Body)
		}
	}
	body1, body10 := ZoneMeasureBody(20.5, 10, 500), ZoneMeasureBody(18.5, 80, 500)
	e.SetZoneMeasure(1, body1)
	e.SetZoneMeasure(10, body10)
	get := func(mid uint16, path string, token byte) *CoAPMessage {
		t.Helper()
		return synthAnswer(t, in, e.OnFrame(synthZoneUplink(t, in, ru.WireEUI(), CoAPReq{
			Type: "CON", Code: "0.01", MID: mid, Token: []byte{token}, Path: []string{path},
			Options: []CoAPOption{{Num: 6, Val: []byte{}}},
		})), mid)
	}
	for i, tc := range []struct {
		path  string
		token byte
		body  []byte
	}{
		{"z01", 0xa1, body1}, {"z1", 0xa2, body1}, {"z10", 0xa3, body10},
	} {
		m := get(uint16(0x7801+i), tc.path, tc.token)
		if _, ok := m.Option(6); m.Code != "2.05" || !bytes.Equal(m.Payload, tc.body) || !ok {
			t.Errorf("GET %s: %s %x observe=%t, want 2.05 %x with Observe", tc.path, m.Code, m.Payload, ok, tc.body)
		}
	}
	if obs := e.ZoneObservers(1); len(obs) != 1 || obs[0].Token != "a2" {
		t.Errorf("zone 1 observers = %+v, want the registration under a2 that z1 made after z01", obs)
	}
	if obs := e.ZoneObservers(10); len(obs) != 1 || obs[0].Token != "a3" {
		t.Errorf("zone 10 observers = %+v, want the registration under a3", obs)
	}
	input := e.measureETagInput(hexEUI(ru.WireEUI()))
	for _, want := range []string{"face:a109]/z1" + "6040", "face:a109]/z10"} {
		if !bytes.Contains(input, []byte(want)) {
			t.Errorf("the d/config ETag input holds no %s: %q", want, input)
		}
	}
}

// TestRestoreWithOtherETagQueuesRereadForOwnedZone: a thermostat reads a
// changed zone path through its d/config. The ETag of that document hashes the
// 6040 endpoints, so a restart on a build that serves another path form
// rebuilds a document with another ETag than the stored one, and the re-read
// trigger goes out, as for every moved ETag. No trigger exists for the path
// alone.
func TestRestoreWithOtherETagQueuesRereadForOwnedZone(t *testing.T) {
	in := synthInstall(t)
	in.Options.ZoneOwners = map[int]string{4: ZoneOwnerCoordinator}
	ru, _ := synthDevices(t, in)
	stored := NewEmu(in.EmuConfig(), nil)
	stored.OnFrame(moduleReport(t, in, ru, 80, 0x7e01))
	state := stored.ExportDesiredState()
	doc, ok := state.Config[hexEUI(ru)]
	if !ok || len(doc.ETag) == 0 {
		t.Fatalf("stored config of the thermostat = %+v, want a document", state.Config)
	}
	// The stored document is the one a build with another path form served: the
	// same body under another ETag.
	etag := append([]byte{doc.ETag[0] ^ 0xff}, doc.ETag[1:]...)
	tlvs := parseTLVList(doc.Body)
	for i := range tlvs {
		if tlvs[i].Tag == configEtagTag {
			tlvs[i].Val = etag
		}
	}
	state.Config[hexEUI(ru)] = DesiredConfigDocument{Body: encodeTLVs(tlvs), ETag: etag}

	live := NewEmu(in.EmuConfig(), nil)
	live.OnFrame(moduleReport(t, in, ru, 80, 0x7e02))
	drainQueue(t, live, ru)
	if err := live.RestoreDesiredState(state); err != nil {
		t.Fatal(err)
	}
	if total, rereads := rereadQueue(live, ru); total != 1 || rereads != 1 {
		t.Errorf("queue = %d downlinks, %d re-read triggers, want the one trigger", total, rereads)
	}
}
