package tado

import (
	"io"
	"strings"
	"testing"
	"time"
)

func extuiTestEmu(t *testing.T, now time.Time) (*EmuState, *Install) {
	t.Helper()
	in := fixtureInstall(t)
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return now }
	e := NewEmu(cfg, NewUnhandledLogger(io.Discard))
	e.SetTXArmed(func() bool { return true })
	return e, in
}

// TestReadExtuiOncePerDevice: a run reads z/extui once from each declared valve
// and wall thermostat, one spaced read at a time. An unarmed radio queues
// nothing.
func TestReadExtuiOncePerDevice(t *testing.T) {
	now := time.Unix(1000, 0)
	e, in := extuiTestEmu(t, now)
	want := 0
	for _, dev := range in.Devices {
		if (dev.Kind == KindValve || dev.Kind == KindThermostat) && len(dev.WireEUI()) == 8 {
			want++
		}
	}
	if want < 2 {
		t.Fatalf("the fixture has %d valves and thermostats, the test needs 2", want)
	}

	first := e.ReadExtui(now)
	if first == "" {
		t.Fatal("no read for an armed radio")
	}
	if q := e.Queue(first); len(q) != 1 || q[0].Desc != "get z/extui" {
		t.Fatalf("queued %+v, want one get z/extui", q)
	}
	if got := e.ReadExtui(now.Add(time.Second)); got != "" {
		t.Fatalf("second read inside the spacing = %q, want none", got)
	}
	seen := map[string]bool{first: true}
	for at := now.Add(extuiReadSpacing); ; at = at.Add(extuiReadSpacing) {
		key := e.ReadExtui(at)
		if key == "" {
			break
		}
		if seen[key] {
			t.Fatalf("%s was read twice in one run", key)
		}
		seen[key] = true
	}
	if len(seen) != want {
		t.Fatalf("read %d devices, want the %d valves and thermostats", len(seen), want)
	}

	unarmed := NewEmu(in.EmuConfig(), NewUnhandledLogger(io.Discard))
	if got := unarmed.ReadExtui(now); got != "" {
		t.Fatalf("unarmed radio queued a read for %q", got)
	}
}

// TestExtuiReadAnswerDecidesTheWrite: only a 2.05 answer that holds other
// endpoints than the ones of the coordinator, or none, gets the write.
func TestExtuiReadAnswerDecidesTheWrite(t *testing.T) {
	now := time.Unix(1000, 0)
	probe, _ := extuiTestEmu(t, now)
	state, meas, err := extuiDefaultEndpoints(probe.selfEUI)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		code  string
		body  []byte
		write bool
	}{
		{"own endpoints", "2.05", BuildExtuiBody(state, meas), false},
		{"own endpoints with the scheme", "2.05", BuildExtuiBody("coap://"+state, "coap://"+meas), false},
		{"endpoints of another coordinator", "2.05", BuildExtuiBody("[aaaa::21b:c507:1:2]/z/s", "[aaaa::21b:c507:1:2]/z/p"), true},
		{"one endpoint of another coordinator", "2.05", BuildExtuiBody(state, "[aaaa::21b:c507:1:2]/z/p"), true},
		{"empty store", "2.05", make([]byte, 12), true},
		{"no body", "2.05", nil, true},
		{"no endpoints set", "4.06", nil, true},
		{"refused read", "4.04", nil, false},
		{"busy device", "5.03", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := extuiTestEmu(t, now)
			key := e.ReadExtui(now)
			if key == "" {
				t.Fatal("no read")
			}
			var mk midKey
			for k := range e.pendGet {
				if k.eui == key {
					mk = k
				}
			}
			if mk.eui == "" {
				t.Fatal("the read left no pending GET")
			}
			wire := mustHex(key)
			if complete, _ := e.recordGetResult(wire, &CoAPMessage{Type: "ACK", Code: tc.code, MID: mk.mid, Token: e.pendGet[mk].token, Payload: tc.body}); !complete {
				t.Fatal("the answer did not complete the read")
			}
			wrote := false
			for _, item := range e.Queue(key) {
				if item.Desc == "extui lid=pzh" {
					wrote = true
				}
			}
			if wrote != tc.write {
				t.Fatalf("write queued = %t, want %t (queue %+v)", wrote, tc.write, e.Queue(key))
			}
		})
	}
}

// TestRemovedDeviceIsReadAgain: a device that leaves the installation and comes
// back in the same run gets a new z/extui read.
func TestRemovedDeviceIsReadAgain(t *testing.T) {
	e, _ := fixtureEmu(t)
	e.extuiReads[officeEUIHex] = true
	without := variantInstall(t, [2]string{officeDevice, ""}, [2]string{zone3, ""})
	if _, _, err := e.SetInstall(without); err != nil {
		t.Fatal(err)
	}
	if e.extuiReads[officeEUIHex] {
		t.Fatal("the removed device kept its read mark")
	}
}

// extuiPendingRead returns the key of the pending z/extui read of a device.
func extuiPendingRead(t *testing.T, e *EmuState, key string) midKey {
	t.Helper()
	for k := range e.pendGet {
		if k.eui == key {
			return k
		}
	}
	t.Fatal("no pending GET for " + key)
	return midKey{}
}

func extuiWrites(e *EmuState, key string) (n int) {
	for _, item := range e.Queue(key) {
		if item.Desc == "extui lid=pzh" {
			n++
		}
	}
	return n
}

var extuiForeignBody = BuildExtuiBody("[aaaa::21b:c507:1:2]/z/s", "[aaaa::21b:c507:1:2]/z/p")

// TestExtuiReadThroughTheAPIQueuesNoWrite: only the read of ReadExtui decides a
// write. A later read of the same resource, as the API queues it, shows other
// endpoints and changes nothing.
func TestExtuiReadThroughTheAPIQueuesNoWrite(t *testing.T) {
	now := time.Unix(1000, 0)
	e, _ := extuiTestEmu(t, now)
	key := e.ReadExtui(now)
	mk := extuiPendingRead(t, e, key)
	e.recordGetResult(mustHex(key), &CoAPMessage{Type: "ACK", Code: "4.04", MID: mk.mid, Token: e.pendGet[mk].token})
	e.queue[key] = nil

	if err := e.EnqueueGet(key, "z/extui?lid=pzh", []string{"z", "extui"}, []string{"lid=pzh"}); err != nil {
		t.Fatal(err)
	}
	mk = extuiPendingRead(t, e, key)
	e.recordGetResult(mustHex(key), &CoAPMessage{Type: "ACK", Code: "2.05", MID: mk.mid, Token: e.pendGet[mk].token, Payload: extuiForeignBody})
	if n := extuiWrites(e, key); n != 0 {
		t.Fatalf("a read through the API queued %d writes, want 0", n)
	}
}

// TestExtuiAutomaticWriteIsDaemonTraffic: the write that follows the read does
// not give the device the pace of a user command, and the health counts it
// under its own kind.
func TestExtuiAutomaticWriteIsDaemonTraffic(t *testing.T) {
	now := time.Unix(1000, 0)
	e, _ := extuiTestEmu(t, now)
	key := e.ReadExtui(now)
	mk := extuiPendingRead(t, e, key)
	e.recordGetResult(mustHex(key), &CoAPMessage{Type: "ACK", Code: "2.05", MID: mk.mid, Token: e.pendGet[mk].token, Payload: extuiForeignBody})
	if n := extuiWrites(e, key); n != 1 {
		t.Fatalf("%d writes queued, want 1", n)
	}
	if o := e.queueOrigin(key); o != OriginRefresh {
		t.Fatalf("queue origin = %d, want OriginRefresh", o)
	}
	if got := (Action{Job: extuiAutoKind}).JobKind(); got != "extui" {
		t.Fatalf("job kind = %q, want extui", got)
	}

	if err := e.EnqueueExtuiPZH(key, "", ""); err != nil {
		t.Fatal(err)
	}
	if o := e.queueOrigin(key); o != OriginUser {
		t.Fatalf("queue origin with a write of the API = %d, want OriginUser", o)
	}
}

// TestExtuiQueuedWriteWins: a write that the API queued while the read was on
// its way keeps its endpoints. The answer to the read adds no second write.
func TestExtuiQueuedWriteWins(t *testing.T) {
	now := time.Unix(1000, 0)
	e, _ := extuiTestEmu(t, now)
	key := e.ReadExtui(now)
	mk := extuiPendingRead(t, e, key)
	if err := e.EnqueueExtuiPZH(key, "[aaaa::21b:c507:1:2]/z/s", "[aaaa::21b:c507:1:2]/z/p"); err != nil {
		t.Fatal(err)
	}
	e.recordGetResult(mustHex(key), &CoAPMessage{Type: "ACK", Code: "2.05", MID: mk.mid, Token: e.pendGet[mk].token, Payload: extuiForeignBody})
	if n := extuiWrites(e, key); n != 1 {
		t.Fatalf("%d writes queued, want the 1 of the API", n)
	}
}

// TestExtuiWriteSurvivesTheReadAnswer: the answer to the read closes the GET at
// the head of the queue and keeps the write that the answer queued. The next
// downlink sends that write.
func TestExtuiWriteSurvivesTheReadAnswer(t *testing.T) {
	now := time.Unix(1000, 0)
	e, _ := extuiTestEmu(t, now)
	key := e.ReadExtui(now)
	if key == "" {
		t.Fatal("no read")
	}
	wire := mustHex(key)
	if _, ok := e.nextDownlink(wire, ShortFromWire(wire)); !ok {
		t.Fatal("the read was not sent")
	}
	mk := extuiPendingRead(t, e, key)
	e.confirmByMID(wire, &CoAPMessage{Type: "ACK", Code: "2.05", MID: mk.mid, Token: e.pendGet[mk].token, Payload: extuiForeignBody})
	if q := e.Queue(key); len(q) != 1 || q[0].Desc != "extui lid=pzh" {
		t.Fatalf("queue after the answer = %+v, want the extui write alone", q)
	}
	if acts, ok := e.nextDownlink(wire, ShortFromWire(wire)); !ok || len(acts) == 0 {
		t.Fatalf("the extui write was not sent: %+v", acts)
	}
	if q := e.Queue(key); len(q) != 1 || q[0].Desc != "extui lid=pzh" || !q[0].InFlight || q[0].Tries != 1 {
		t.Fatalf("queue after the next downlink = %+v, want the extui write on its first try", q)
	}
}

// TestSessionRequestReadsExtuiAgain: a device asks for a session when it joins
// again, as after a restart, and it holds its endpoints in RAM. So the request
// takes the read mark away, and a retransmission of it does not.
func TestSessionRequestReadsExtuiAgain(t *testing.T) {
	dev := mustHex("02a6cefa07c51b00")
	key := hexEUI(dev)
	request := func(mid uint16) []byte {
		return deviceUplink(t, dev, CoAPReq{
			Type: "CON", Code: "0.02", MID: mid, Token: []byte{0x09},
			Path: []string{"auth", "token"}, Options: []CoAPOption{optOctets}, Payload: mustHex("0102"),
		})
	}
	e, _, _ := newTestEmu(t)
	e.extuiReads[key] = true
	e.OnFrame(request(0x0301))
	if e.extuiReads[key] {
		t.Fatal("the session request kept the read mark")
	}
	e.extuiReads[key] = true
	e.OnFrame(request(0x0301))
	if !e.extuiReads[key] {
		t.Fatal("a retransmission of the session request took the read mark away")
	}
}

// TestPaddedFragmentedAnswerIsNoUnhandledEvent: a device sends its whole
// response buffer, so its answer to GET z/extui ends in zero bytes and takes
// two fragments (plant of the owner, 2026-12-03: 134 bytes, 68 of them zero).
// The zero bytes are no records, and a fragment is no parse failure. The first
// fragment ends inside a text value here, as the one of a device does, so it
// holds nothing that reads as a packet or as a record list.
func TestPaddedFragmentedAnswerIsNoUnhandledEvent(t *testing.T) {
	dev := mustHex("02a6cefa07c51b00")
	e, log, _ := newTestEmu(t)
	body := BuildExtuiBody(strings.Repeat("s", 60), strings.Repeat("p", 60))
	body = append(body, make([]byte, 68)...)
	pkt, err := BuildCoAP(CoAPReq{
		Type: "ACK", Code: "2.05", MID: 0x7311, Token: []byte{0x74}, Payload: body,
		SrcEUI: dev, DstEUI: BridgeEUI, SrcPort: coapPort, DstPort: bridgeCoAPPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	fragments, err := Fragment6LoWPANDatagram(pkt, 0x7311)
	if err != nil {
		t.Fatal(err)
	}
	if len(fragments) < 2 {
		t.Fatalf("%d fragments, the answer must take two", len(fragments))
	}
	for i, fragment := range fragments {
		frame, err := BuildDataPending(NetworkKey, byte(i), BridgeEUI, dev[:5], WrapAppPayload(fragment, uint32(i+1), nil))
		if err != nil {
			t.Fatal(err)
		}
		e.OnFrame(frame.Bytes())
	}
	if st := e.Stats(); st.Reassembled != 1 || st.ICMPv6 != 0 {
		t.Fatalf("reassembled %d datagrams and counted %d ICMPv6 frames, want 1 and 0", st.Reassembled, st.ICMPv6)
	}
	counts := log.Counts()
	if n := countPrefix(counts, rsnUnknownTag); n != 0 {
		t.Errorf("%d unknown tags logged for the zero bytes: %v", n, counts)
	}
	if n := counts[rsnAppParse]; n != 0 {
		t.Errorf("%d parse failures logged for a fragment: %v", n, counts)
	}
	for _, n := range e.Nodes() {
		if _, ok := n.Telemetry["0000"]; ok {
			t.Errorf("the zero bytes reached the telemetry of %s: %v", n.Short, n.Telemetry)
		}
	}
}

// TestExtuiReadWithoutAnswerIsSentAgain: a read that ends with no answer is
// sent again after extuiReadRetry, up to extuiReadTries reads, and an answer
// ends the reads of the run.
func TestExtuiReadWithoutAnswerIsSentAgain(t *testing.T) {
	now := time.Unix(1000, 0)
	e, _ := extuiTestEmu(t, now)
	key := e.ReadExtui(now)
	if key == "" {
		t.Fatal("no read")
	}
	reads := func(at time.Time) (n int) {
		for {
			e.extuiReadAt = time.Time{} // no spacing: every read that is due goes out at once
			got := e.ReadExtui(at)
			if got == "" {
				return n
			}
			if got == key {
				n++
			}
		}
	}
	if n := reads(now.Add(extuiReadRetry - time.Second)); n != 0 {
		t.Fatalf("%d reads inside the retry wait, want 0", n)
	}
	at := now
	for try := 2; try <= extuiReadTries; try++ {
		at = at.Add(extuiReadRetry + time.Hour)
		if n := reads(at); n != 1 {
			t.Fatalf("read %d: %d reads after the retry wait, want 1", try, n)
		}
	}
	if n := reads(at.Add(24 * time.Hour)); n != 0 {
		t.Fatalf("%d reads after %d tries, want 0", n, extuiReadTries)
	}

	e, _ = extuiTestEmu(t, now)
	key = e.ReadExtui(now)
	mk := extuiPendingRead(t, e, key)
	e.recordGetResult(mustHex(key), &CoAPMessage{Type: "ACK", Code: "4.04", MID: mk.mid, Token: e.pendGet[mk].token})
	if n := reads(now.Add(24 * time.Hour)); n != 0 {
		t.Fatalf("%d reads after an answer, want 0", n)
	}
}
