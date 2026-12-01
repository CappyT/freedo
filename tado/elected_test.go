package tado

import (
	"io"
	"reflect"
	"strings"
	"testing"
)

const electedHeader = `
version: 1
home_id: 7654321
network_key: "000102030405060708090a0b0c0d0e0f"
coordinator:
  eui: "1000000000c51b00"
  serial: IB0000000001
devices:
  - {kind: thermostat, eui: "2000000000c51b00", serial: RU0000000001, label: hall}
  - {kind: valve, eui: "3000000000c51b00", serial: VA0000000001, label: first}
  - {kind: valve, eui: "3100000000c51b00", serial: VA0000000002, label: second}
  - {kind: sensor, eui: "3200000000c51b00", serial: SU0000000001, label: probe}
circuits:
  - {id: 1, name: house, heat_source: RU0000000001}
`

// electedInstall parses the synthetic installation with zones and options as
// given.
func electedInstall(t *testing.T, zones, options string) *Install {
	t.Helper()
	doc := electedHeader + "zones:\n" + zones + "options:\n  utc_offset_min: 60\n" + options
	in, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return in
}

func electedRole(t *testing.T, in *Install, serial string, zone int) byte {
	t.Helper()
	dev, err := in.Resolve(serial)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range initialNodeTable(in, dev) {
		if int(r.Node) == zone {
			return r.Role
		}
	}
	return 0
}

// queuedZoneRole returns the zone 1 role that the d/config write queued to wire
// carries, and whether the write holds one.
func queuedZoneRole(t *testing.T, e *EmuState, wire []byte) (byte, bool) {
	t.Helper()
	for _, d := range e.queue[hexEUI(wire)] {
		if d.kind != "config" {
			continue
		}
		m, err := ParseCoAP(d.coap)
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range nodeTableRecs(parseTLVList(m.Payload)) {
			if rec.Node == 1 {
				return rec.Role, true
			}
		}
	}
	return 0, false
}

// TestDefaultElectedPick: the rule that picks the default elected device of a
// device-owned heating zone with no declared reporter: the declared measuring
// device, a wireless sensor, the wall thermostat, then the first member. A
// change of the rule touches defaultElected and this table only.
func TestDefaultElectedPick(t *testing.T) {
	const head = "  - {number: 1, name: z, kind: heating, circuit: 1, "
	for _, tc := range []struct {
		name, members, want, why string
	}{
		{"measuring device beats a sensor and a thermostat",
			"members: [RU0000000001, SU0000000001, VA0000000001, VA0000000002], measuring_device: VA0000000002}",
			"VA0000000002", "it is the measuring device"},
		{"measuring device is the thermostat",
			"members: [VA0000000001, SU0000000001, RU0000000001], measuring_device: RU0000000001}",
			"RU0000000001", "it is the measuring device"},
		{"measuring device is the sensor",
			"members: [VA0000000001, SU0000000001], measuring_device: SU0000000001}",
			"SU0000000001", "it is the measuring device"},
		{"sensor beats the thermostat and the valves",
			"members: [VA0000000001, RU0000000001, SU0000000001]}",
			"SU0000000001", "it is the wireless sensor member"},
		{"thermostat beats the valves",
			"members: [VA0000000002, RU0000000001, VA0000000001]}",
			"RU0000000001", "it is the wall thermostat member"},
		{"valves only, first member",
			"members: [VA0000000002, VA0000000001]}",
			"VA0000000002", "it is the first member"},
		{"lone valve", "members: [VA0000000001]}", "VA0000000001", "it is the only member"},
		{"lone sensor", "members: [SU0000000001]}", "SU0000000001", "it is the only member"},
		{"lone thermostat", "members: [RU0000000001]}", "RU0000000001", "it is the only member"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := electedInstall(t, head+tc.members+"\n", "")
			members, err := in.ZoneMembers(1)
			if err != nil {
				t.Fatal(err)
			}
			z, _ := in.ZoneByNumber(1)
			d, why := defaultElected(in, z, members)
			if d.Serial != tc.want || why != tc.why {
				t.Errorf("defaultElected = %s, %q; want %s, %q", d.Serial, why, tc.want, tc.why)
			}
			if got, err := in.ElectedDevice(1); err != nil || got != d {
				t.Errorf("ElectedDevice = %v, %v; want the default pick %s", got, err, d.Serial)
			}
		})
	}
}

// TestElectedDeviceHoldsBit3: a device-owned heating zone with no declared
// reporter has one device with 015e bit 3, and the zone document (63a0, 6040),
// ZoneOwner and isZoneOwner name that device. A zone the coordinator owns has
// none.
func TestElectedDeviceHoldsBit3(t *testing.T) {
	const (
		zoneHead = "  - {number: 1, name: z, kind: heating, circuit: 1, "
		elected  = byte(0x0d)
		plain    = byte(0x05)
	)
	for _, tc := range []struct {
		name    string
		zone    string
		options string
		roles   map[string]byte // role of each device in zone 1
		holder  string          // "" when no device holds bit 3
	}{
		{
			name: "valves only, first member",
			zone: zoneHead + "members: [VA0000000001, VA0000000002]}\n",
			roles: map[string]byte{"VA0000000001": elected, "VA0000000002": plain,
				"RU0000000001": 0x02, "SU0000000001": 0},
			holder: "VA0000000001",
		},
		{
			name: "thermostat heat source is the first member",
			zone: zoneHead + "members: [RU0000000001, VA0000000001]}\n",
			roles: map[string]byte{"RU0000000001": 0x0b, "VA0000000001": plain,
				"VA0000000002": 0, "SU0000000001": 0},
			holder: "RU0000000001",
		},
		{
			name: "thermostat heat source beats a valve ahead of it",
			zone: zoneHead + "members: [VA0000000001, RU0000000001, VA0000000002]}\n",
			roles: map[string]byte{"VA0000000001": plain, "RU0000000001": 0x0b,
				"VA0000000002": plain, "SU0000000001": 0},
			holder: "RU0000000001",
		},
		{
			name: "sensor beats the thermostat and a valve",
			zone: zoneHead + "members: [VA0000000001, RU0000000001, SU0000000001]}\n",
			roles: map[string]byte{"VA0000000001": plain, "RU0000000001": 0x03,
				"SU0000000001": elected, "VA0000000002": 0},
			holder: "SU0000000001",
		},
		{
			name: "measuring device beats a sensor",
			zone: zoneHead + "members: [VA0000000001, SU0000000001], measuring_device: VA0000000001}\n",
			roles: map[string]byte{"VA0000000001": elected, "SU0000000001": plain,
				"RU0000000001": 0x02, "VA0000000002": 0},
			holder: "VA0000000001",
		},
		{
			name: "measuring device set",
			zone: zoneHead + "members: [VA0000000001, VA0000000002], measuring_device: VA0000000002}\n",
			roles: map[string]byte{"VA0000000001": plain, "VA0000000002": elected,
				"RU0000000001": 0x02, "SU0000000001": 0},
			holder: "VA0000000002",
		},
		{
			name: "measuring device is the thermostat heat source",
			zone: zoneHead + "members: [VA0000000001, RU0000000001], measuring_device: RU0000000001}\n",
			roles: map[string]byte{"VA0000000001": plain, "RU0000000001": 0x0b,
				"VA0000000002": 0, "SU0000000001": 0},
			holder: "RU0000000001",
		},
		{
			name: "sensor zone",
			zone: zoneHead + "members: [VA0000000001, SU0000000001], measuring_device: SU0000000001}\n",
			roles: map[string]byte{"VA0000000001": plain, "SU0000000001": elected,
				"RU0000000001": 0x02, "VA0000000002": 0},
			holder: "SU0000000001",
		},
		{
			name: "declared reporter wins",
			zone: zoneHead + "members: [VA0000000001, VA0000000002, SU0000000001], reporter: VA0000000002, measuring_device: VA0000000001}\n",
			roles: map[string]byte{"VA0000000001": plain, "VA0000000002": elected,
				"RU0000000001": 0x02, "SU0000000001": plain},
			holder: "VA0000000002",
		},
		{
			name:    "coordinator owned",
			zone:    zoneHead + "members: [VA0000000001, VA0000000002]}\n",
			options: "  zone_owner: {1: coordinator}\n",
			roles: map[string]byte{"VA0000000001": plain, "VA0000000002": plain,
				"RU0000000001": 0x02, "SU0000000001": 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := electedInstall(t, tc.zone, tc.options)
			holders := 0
			for serial, want := range tc.roles {
				got := electedRole(t, in, serial, 1)
				if got != want {
					t.Errorf("%s 015e role for zone 1 = %#02x, want %#02x", serial, got, want)
				}
				if got&roleElected != 0 {
					holders++
				}
			}
			if wantHolders := map[bool]int{true: 1, false: 0}[tc.holder != ""]; holders != wantHolders {
				t.Errorf("%d devices hold bit 3, want %d", holders, wantHolders)
			}

			doc, err := BuildZoneConfigDocument(in, 1)
			if err != nil {
				t.Fatal(err)
			}
			var owner, measure string
			for _, tlv := range parseTLVList(doc.Body) {
				switch tlv.Tag {
				case zoneConfigTagOwner:
					owner = string(tlv.Val)
				case zoneConfigTagMeasure:
					measure = string(tlv.Val)
				}
			}
			e := NewEmu(in.EmuConfig(), NewUnhandledLogger(io.Discard))
			if tc.holder == "" {
				if _, err := in.ElectedDevice(1); err == nil {
					t.Error("ElectedDevice names a device in a zone the coordinator owns")
				}
				if want := zoneConfigEndpointWire(in.CoordinatorEUI(), "s"); owner != want {
					t.Errorf("63a0 = %s, want the coordinator %s", owner, want)
				}
				for serial := range tc.roles {
					dev, _ := in.Resolve(serial)
					if e.isZoneOwner(1, dev.WireEUI()) {
						t.Errorf("isZoneOwner(%s) is true in a coordinator-owned zone", serial)
					}
				}
				return
			}
			holder, err := in.Resolve(tc.holder)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := in.ElectedDevice(1); err != nil || got != holder {
				t.Errorf("ElectedDevice = %v, %v; want %s", got, err, tc.holder)
			}
			if want := zoneConfigEndpointWire(holder.WireEUI(), "s"); owner != want {
				t.Errorf("63a0 = %s, want the bit-3 holder %s", owner, want)
			}
			if want := zoneConfigEndpointWire(holder.WireEUI(), "p"); measure != want {
				t.Errorf("6040 = %s, want the bit-3 holder %s", measure, want)
			}
			if got := e.ZoneOwner(1); got != holder.Short() {
				t.Errorf("ZoneOwner = %q, want %q", got, holder.Short())
			}
			for serial := range tc.roles {
				dev, _ := in.Resolve(serial)
				if got, want := e.isZoneOwner(1, dev.WireEUI()), dev == holder; got != want {
					t.Errorf("isZoneOwner(%s) = %v, want %v", serial, got, want)
				}
			}
		})
	}
}

// TestDemandReporterStaysDeclared: DemandReporter and DeclaredReporter name
// only a declared reporter, so a default election never reaches the stored
// roles or the API.
func TestDemandReporterStaysDeclared(t *testing.T) {
	in := electedInstall(t, "  - {number: 1, name: z, kind: heating, circuit: 1, members: [VA0000000001, VA0000000002]}\n", "")
	if d, err := in.DemandReporter(1); err == nil {
		t.Errorf("DemandReporter = %s, want an error: nothing is declared", d.Serial)
	}
	if d, err := in.DeclaredReporter(1); err == nil {
		t.Errorf("DeclaredReporter = %s, want an error: nothing is declared", d.Serial)
	}
	if d, err := in.ElectedDevice(1); err != nil || d.Serial != "VA0000000001" {
		t.Errorf("ElectedDevice = %v, %v; want VA0000000001", d, err)
	}
}

// TestHotWaterZoneElectionUnchanged: a hot-water zone has no default election.
// Its members keep the elected bit, as before.
func TestHotWaterZoneElectionUnchanged(t *testing.T) {
	in := electedInstall(t,
		"  - {number: 0, name: water, kind: hotwater, members: [RU0000000001]}\n"+
			"  - {number: 1, name: z, kind: heating, circuit: 1, members: [VA0000000001]}\n", "")
	if _, err := in.ElectedDevice(0); err == nil {
		t.Error("ElectedDevice(0) names a device without a declared reporter")
	}
	ru, _ := in.Resolve("RU0000000001")
	want := []NodeTableRec{{Role: 0x0d, Node: 0}, {Role: 0x02, Node: 1}}
	if got := initialNodeTable(in, ru); !reflect.DeepEqual(got, want) {
		t.Errorf("thermostat records = %v, want %v", got, want)
	}
}

func TestCheckReporterNamesDefaultElection(t *testing.T) {
	warn := func(zone, options string) string {
		in := electedInstall(t, zone, options)
		return strings.Join(in.Warnings(), "\n")
	}
	const head = "  - {number: 1, name: z, kind: heating, circuit: 1, "
	got := warn(head+"members: [VA0000000001, VA0000000002]}\n", "")
	if !strings.Contains(got, "the coordinator elects VA0000000001 (first) by default, because it is the first member") {
		t.Errorf("warnings = %s, want the default election named", got)
	}
	if !strings.Contains(got, "declare a reporter to choose another member") {
		t.Errorf("warnings = %s, want the hint to declare a reporter in a room with several members", got)
	}
	got = warn(head+"members: [VA0000000001]}\n", "")
	if !strings.Contains(got, "elects VA0000000001 (first) by default, because it is the only member") || strings.Contains(got, "choose another member") {
		t.Errorf("warnings = %s, want the lone member named with no hint to choose another", got)
	}
	got = warn(head+"members: [VA0000000001, VA0000000002], measuring_device: VA0000000002}\n", "")
	if !strings.Contains(got, "elects VA0000000002 (second) by default, because it is the measuring device") {
		t.Errorf("warnings = %s, want the measuring device named", got)
	}
	got = warn(head+"members: [VA0000000001, SU0000000001]}\n", "")
	if strings.Contains(got, "not its demand reporter") || !strings.Contains(got, "elects SU0000000001 (probe) by default, because it is the wireless sensor member") {
		t.Errorf("warnings = %s, want no sensor warning: the sensor is the default elected device", got)
	}
	got = warn(head+"members: [VA0000000001, SU0000000001], measuring_device: VA0000000001}\n", "")
	if !strings.Contains(got, "wireless sensor SU0000000001") {
		t.Errorf("warnings = %s, want a sensor warning: the valve is the default elected device", got)
	}
	got = warn(head+"members: [VA0000000001, VA0000000002]}\n", "  zone_owner: {1: coordinator}\n")
	if !strings.Contains(got, "no primary bit") || strings.Contains(got, "by default") {
		t.Errorf("warnings = %s, want the coordinator-owned warning unchanged", got)
	}
}

// TestSetInstallQueuesRereadForDefaultElection: a change of the default elected
// device rebuilds the d/config 015e records of the old and the new holder. The
// valve takes a config write, the wall thermostat takes the re-read trigger,
// and a device whose record is the same takes nothing.
func TestSetInstallQueuesRereadForDefaultElection(t *testing.T) {
	const members = "members: [RU0000000001, VA0000000001, VA0000000002]"
	before := electedInstall(t, "  - {number: 1, name: z, kind: heating, circuit: 1, "+members+"}\n", "")
	after := electedInstall(t, "  - {number: 1, name: z, kind: heating, circuit: 1, "+members+", measuring_device: VA0000000001}\n", "")

	wire := func(serial string) []byte {
		d, err := before.Resolve(serial)
		if err != nil {
			t.Fatal(err)
		}
		return d.WireEUI()
	}
	ru, first, second := wire("RU0000000001"), wire("VA0000000001"), wire("VA0000000002")

	e := NewEmu(before.EmuConfig(), NewUnhandledLogger(io.Discard))
	e.OnFrame(moduleReport(t, before, ru, 71, 0x7a01))
	drainQueue(t, e, ru)
	drainQueue(t, e, wire("SU0000000001"))
	e.node(first).LastID = 1
	e.node(second).LastID = 1

	role := func(wire []byte) byte {
		for _, rec := range nodeTableRecs(parseTLVList(e.cfgDoc[hexEUI(wire)].body)) {
			if rec.Node == 1 {
				return rec.Role
			}
		}
		return 0
	}
	if got := role(ru); got != 0x0b {
		t.Fatalf("thermostat role starts at %#02x, want 0x0b", got)
	}
	if e.ConfigRereadQueued(hexEUI(ru)) || queuedDownlinks(e) != 0 {
		t.Fatalf("%d downlinks queued before the reload, want none", queuedDownlinks(e))
	}

	if _, _, err := e.SetInstall(after); err != nil {
		t.Fatal(err)
	}
	if got := role(ru); got != 0x03 {
		t.Errorf("thermostat role = %#02x, want 0x03 after it lost the election", got)
	}
	if got := role(first); got != 0x0d {
		t.Errorf("new holder role = %#02x, want 0x0d", got)
	}
	if !e.ConfigRereadQueued(hexEUI(ru)) {
		t.Error("the thermostat has no re-read trigger queued")
	}
	if total, _ := rereadQueue(e, first); total != 1 {
		t.Errorf("%d downlinks queued to the new holder, want its config write", total)
	}
	if total, _ := rereadQueue(e, second); total != 0 {
		t.Errorf("%d downlinks queued to a valve whose record did not move, want none", total)
	}

	// The valve case: the old holder is a valve.
	e = NewEmu(after.EmuConfig(), NewUnhandledLogger(io.Discard))
	e.node(first).LastID = 1
	e.node(second).LastID = 1
	if _, _, err := e.SetInstall(electedInstall(t, "  - {number: 1, name: z, kind: heating, circuit: 1, "+members+", measuring_device: VA0000000002}\n", "")); err != nil {
		t.Fatal(err)
	}
	for w, want := range map[string]byte{hexEUI(first): 0x05, hexEUI(second): 0x0d} {
		wire := mustHex(w)
		if total, _ := rereadQueue(e, wire); total != 1 {
			t.Errorf("%d downlinks queued to %x, want its config write", total, wire)
		}
		if role, ok := queuedZoneRole(t, e, wire); !ok || role != want {
			t.Errorf("the write queued to %x carries role %#02x (present=%v), want %#02x", wire, role, ok, want)
		}
	}
	if got := role(first); got != 0x05 {
		t.Errorf("old valve holder role = %#02x, want 0x05", got)
	}
	if got := role(second); got != 0x0d {
		t.Errorf("new valve holder role = %#02x, want 0x0d", got)
	}
}

// TestSetInstallElectsAgainWhenTheOwnerLeaves: the firmware has no takeover, so
// the reload that takes the elected device out of its zone, by a member change
// or by a device removal, writes the next elected device its bit 3 at once.
func TestSetInstallElectsAgainWhenTheOwnerLeaves(t *testing.T) {
	const head = "  - {number: 1, name: z, kind: heating, circuit: 1, "
	const tail = "options:\n  utc_offset_min: 60\n"
	before := electedInstall(t, head+"members: [VA0000000001, VA0000000002]}\n", "")
	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"member change", electedHeader + "zones:\n" + head + "members: [VA0000000002]}\n" + tail},
		{"device removal", strings.Replace(electedHeader,
			"  - {kind: valve, eui: \"3000000000c51b00\", serial: VA0000000001, label: first}\n", "", 1) +
			"zones:\n" + head + "members: [VA0000000002]}\n" + tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, err := Parse([]byte(tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			wire := func(serial string) []byte {
				d, err := before.Resolve(serial)
				if err != nil {
					t.Fatal(err)
				}
				return d.WireEUI()
			}
			first, second := wire("VA0000000001"), wire("VA0000000002")
			e := NewEmu(before.EmuConfig(), NewUnhandledLogger(io.Discard))
			e.node(first).LastID = 1
			e.node(second).LastID = 1
			zoneRoleOf := func(w []byte) byte {
				for _, rec := range nodeTableRecs(parseTLVList(e.cfgDoc[hexEUI(w)].body)) {
					if rec.Node == 1 {
						return rec.Role
					}
				}
				return 0
			}
			if zoneRoleOf(first) != 0x0d || zoneRoleOf(second) != 0x05 {
				t.Fatalf("roles start at %#02x and %#02x, want 0x0d and 0x05", zoneRoleOf(first), zoneRoleOf(second))
			}
			if _, _, err := e.SetInstall(after); err != nil {
				t.Fatal(err)
			}
			if got := zoneRoleOf(second); got != 0x0d {
				t.Errorf("the next member has role %#02x, want 0x0d", got)
			}
			if total, _ := rereadQueue(e, second); total != 1 {
				t.Errorf("%d downlinks queued to the next elected valve, want its config write", total)
			}
			if role, ok := queuedZoneRole(t, e, second); !ok || role != 0x0d {
				t.Errorf("the queued write carries role %#02x (present=%v), want 0x0d", role, ok)
			}
			if got, err := after.ElectedDevice(1); err != nil || got.Serial != "VA0000000002" {
				t.Errorf("ElectedDevice = %v, %v; want VA0000000002", got, err)
			}
		})
	}
}
