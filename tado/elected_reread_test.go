package tado

import (
	"io"
	"testing"
)

// TestSetInstallRereadsAValveWithNoLogicalID: a valve that has no zone id and
// has sent no uplink cannot take the d/config write. When its 015e changes it
// gets the re-read trigger, an empty PUT d/config, and a valve whose document did
// not move gets none.
func TestSetInstallRereadsAValveWithNoLogicalID(t *testing.T) {
	const head = "  - {number: 1, name: z, kind: heating, circuit: 1, "
	before := electedInstall(t, head+"members: [VA0000000001, VA0000000002]}\n", "")
	after := electedInstall(t, head+"members: [VA0000000001, VA0000000002], measuring_device: VA0000000002}\n", "")
	first, second := before.Devices[1].WireEUI(), before.Devices[2].WireEUI()

	e := NewEmu(before.EmuConfig(), NewUnhandledLogger(io.Discard))
	if _, ok := e.deviceID(first, e.nodes[hexEUI(first)]); ok {
		t.Fatal("the valve has a logical id: the test needs one with none")
	}
	if _, _, err := e.SetInstall(after); err != nil {
		t.Fatal(err)
	}
	for _, w := range [][]byte{first, second} {
		if !e.ConfigRereadQueued(hexEUI(w)) {
			t.Errorf("valve %x has no re-read trigger queued after its 015e moved", w)
		}
		if total, _ := rereadQueue(e, w); total != 1 {
			t.Errorf("%d downlinks queued to %x, want the re-read trigger alone", total, w)
		}
	}

	// The valve then sends an uplink and gets a logical id: the next change goes
	// out as a write that replaces the waiting trigger.
	e.node(first).LastID = 1
	if _, _, err := e.SetInstall(before); err != nil {
		t.Fatal(err)
	}
	if e.ConfigRereadQueued(hexEUI(first)) {
		t.Error("the re-read trigger still waits behind the d/config write that carries the same document")
	}
	if total, _ := rereadQueue(e, first); total != 1 {
		t.Errorf("%d downlinks queued to the valve, want the config write alone", total)
	}

	e = NewEmu(before.EmuConfig(), NewUnhandledLogger(io.Discard))
	if _, _, err := e.SetInstall(before); err != nil {
		t.Fatal(err)
	}
	for _, w := range [][]byte{first, second} {
		if e.ConfigRereadQueued(hexEUI(w)) {
			t.Errorf("valve %x has a re-read trigger queued and its document did not move", w)
		}
	}
}
