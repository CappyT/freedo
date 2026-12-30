package daemon

import (
	"errors"
	"io"
	"testing"
	"time"

	"freedo/cc1101"
	"freedo/internal/radio"
	"freedo/tado"
)

// zoneRelayFrame builds an uplink from sender whose IPv6 destination is target,
// so the coordinator relays it.
func zoneRelayFrame(t *testing.T, sender, target *tado.Device, req tado.CoAPReq, seq byte, ctr uint32) []byte {
	t.Helper()
	return zoneFrame(t, sender, target.WireEUI(), req, seq, ctr)
}

// zoneFrame builds an uplink from sender on the zone addressing mode, for the
// device or the coordinator with the wire EUI.
func zoneFrame(t *testing.T, sender *tado.Device, wire []byte, req tado.CoAPReq, seq byte, ctr uint32) []byte {
	t.Helper()
	req.SrcEUI, req.DstEUI = sender.WireEUI(), wire
	msg, err := tado.BuildContextCoAP(req)
	if err != nil {
		t.Fatal(err)
	}
	iid := make([]byte, len(wire))
	for i := range wire {
		iid[i] = wire[len(wire)-1-i]
	}
	iid[0] ^= 0x02
	pkt := append([]byte{0x7e, 0xf5, 0x00}, iid...)
	pkt = append(pkt, msg[3:]...)
	frame, err := tado.BuildData(defaultInstall.NetworkKey(), seq, defaultInstall.CoordinatorEUI(), sender.WireEUI()[:5], tado.WrapAppPayload(pkt, ctr, nil))
	if err != nil {
		t.Fatal(err)
	}
	return frame.Bytes()
}

func zonePush(mid uint16, zone string) tado.CoAPReq {
	return tado.CoAPReq{
		Type: "CON", Code: "0.03", MID: mid, Token: []byte{byte(mid)},
		Path: []string{"z", "p"}, Query: []string{"lid=" + zone},
		Payload: tado.TLV{Tag: "40a0", Val: []byte{56}}.Encode(),
	}
}

func newZoneRelayDaemon(t *testing.T, now time.Time) (*daemon, *tado.EmuState, *immediateTestRadio, *manualRetryClock, *tado.Device, *tado.Device) {
	t.Helper()
	cfg := defaultInstall.EmuConfig()
	cfg.Now = func() time.Time { return now }
	emu := tado.NewEmu(cfg, tado.NewUnhandledLogger(io.Discard))
	sender, err := defaultInstall.Resolve("0a01")
	if err != nil {
		t.Fatal(err)
	}
	target, err := defaultInstall.Resolve(dhwNode)
	if err != nil {
		t.Fatal(err)
	}
	radio := newImmediateTestRadio(false, nil)
	radio.cslQueue, radio.accept = true, true
	d := newDaemon(defaultInstall, emu, radio, false, "live")
	clock := newManualRetryClock()
	d.retryAfter, d.retryNow = clock.after, func() time.Time { return now }
	t.Cleanup(func() { close(d.done) })
	return d, emu, radio, clock, sender, target
}

// TestZoneRelayPiggybackHoldsAcceptedAttempt: an uplink that races a relay the
// ESP holds must not rebuild it under a new MAC seq, and a corrupted Enhanced
// ACK retries on the relay backoff, not after 30 s.
func TestZoneRelayPiggybackHoldsAcceptedAttempt(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	d, emu, immediate, clock, sender, target := newZoneRelayDaemon(t, now)
	emu.OnFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x30, 800))
	if n := emu.Pending(dhwNode); n != 1 {
		t.Fatalf("pending=%d, want 1", n)
	}
	report := tado.CoAPReq{Type: "NON", Code: "0.03", MID: 0x7001, Path: []string{"d", "x", "sen"}}
	d.handleFrame(deviceRequestUplink(t, target, report, 0x40), true)
	report.MID++
	d.handleFrame(deviceRequestUplink(t, target, report, 0x41), true)
	attempts := immediate.queuedAttempts()
	if len(attempts) != 1 || !attempts[0].ZoneRelay {
		t.Fatalf("attempts=%+v, want one zone relay attempt", attempts)
	}
	clock.noTimer(t)

	d.handleCSLCompletion(radio.CSLCompletion{Action: attempts[0], Result: &cc1101.CSLTxResult{Sent: 23}, Err: errors.New("CSLTX received invalid Enhanced ACK")})
	if delay := clock.wait(t); delay != zoneRelayRetryBackoff {
		t.Fatalf("retry delay=%s, want %s", delay, zoneRelayRetryBackoff)
	}
}

// TestZoneRelayDeliveryChainsNextDispatch: the Enhanced ACK that closes one
// relay sends the next one for the same target at once.
func TestZoneRelayDeliveryChainsNextDispatch(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 39, 29, 0, time.UTC)
	d, emu, _, _, sender, target := newZoneRelayDaemon(t, now)
	emu.OnFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x30, 800))
	emu.OnFrame(zoneRelayFrame(t, sender, target, zonePush(0x2202, "8"), 0x31, 801))
	first, ok, err := emu.NextQueuedDownlink(dhwNode)
	if err != nil || !ok || len(first) != 1 {
		t.Fatalf("first=%+v ok=%t err=%v", first, ok, err)
	}
	ack := tado.BuildEnhAck(first[0].Bytes[2], defaultInstall.CoordinatorEUI(), target.WireEUI(), 0)
	completion := radio.CSLCompletion{
		Action: first[0],
		Result: &cc1101.CSLTxResult{Sent: 23, Ack: &cc1101.RxFrame{Payload: ack, CRCOK: true}},
		Frames: [][]byte{ack},
	}
	d.handleCSLCompletion(completion)
	for _, frame := range completion.Frames {
		d.handleFrame(frame, false)
	}
	d.chainQueuedDispatch(completion)
	if n := emu.Pending(dhwNode); n != 1 {
		t.Fatalf("pending=%d, want the second relay", n)
	}
	if !d.dispatchDue[dhwNode] {
		t.Fatalf("dispatch due=%v, want the next relay dispatched now", d.dispatchDue)
	}
}

// popDispatch runs the one dispatch that is due, as the daemon loop does.
func popDispatch(t *testing.T, d *daemon, emu *tado.EmuState, want string) {
	t.Helper()
	if len(d.dispatchQ) != 1 || !d.dispatchDue[want] {
		t.Fatalf("dispatch due=%v queue=%v, want %s", d.dispatchDue, d.dispatchQ, want)
	}
	d.dispatchQ = nil
	delete(d.dispatchDue, want)
	d.dispatchQueued(emu, want)
}

// TestZoneRelayDispatchedAtOnce: a relay goes out without an uplink of its
// target, with no train. With no anchor it waits for the next uplink of the
// target, which sends it with the train allowed, and a retransmitted copy asks
// for one more immediate attempt.
func TestZoneRelayDispatchedAtOnce(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	d, emu, immediate, clock, sender, target := newZoneRelayDaemon(t, now)
	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x30, 800), true)
	popDispatch(t, d, emu, target.Serial)
	attempts := immediate.queuedAttempts()
	if len(attempts) != 1 || !attempts[0].ZoneRelay || !attempts[0].NoBootstrap {
		t.Fatalf("attempts=%+v, want one relay with no train", attempts)
	}
	noAnchor := func(a tado.Action) {
		d.processCSLCompletion(radio.CSLCompletion{Action: a, Result: &cc1101.CSLTxResult{}, Err: cc1101.ErrCSLTxNoAnchor})
	}
	noAnchor(attempts[0])
	clock.noTimer(t)
	if q := emu.Queue(target.Serial); len(q) != 1 || q[0].InFlight || q[0].Tries != 0 || len(d.dispatchQ) != 0 {
		t.Fatalf("queue=%+v dispatch=%v, want the relay waiting", q, d.dispatchQ)
	}

	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x31, 801), true)
	popDispatch(t, d, emu, target.Serial)
	attempts = immediate.queuedAttempts()
	if len(attempts) != 2 || !attempts[1].NoBootstrap {
		t.Fatalf("attempts=%+v, want a second one with no train", attempts)
	}
	noAnchor(attempts[1])

	report := tado.CoAPReq{Type: "NON", Code: "0.03", MID: 0x7001, Path: []string{"d", "x", "sen"}}
	d.handleFrame(deviceRequestUplink(t, target, report, 0x40), true)
	attempts = immediate.queuedAttempts()
	if len(attempts) != 3 || attempts[2].NoBootstrap || attempts[2].QueueTry != 1 {
		t.Fatalf("attempts=%+v, want the relay at the uplink", attempts)
	}
}

// TestZoneRelayMissedTriesKeepRelay: immediate attempts that get no Enhanced ACK
// do not drop the relay. A relayed NON answer retries with no hold.
func TestZoneRelayMissedTriesKeepRelay(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	d, emu, immediate, _, sender, target := newZoneRelayDaemon(t, now)
	answer := tado.CoAPReq{Type: "NON", Code: "2.05", MID: 0x2201, Token: []byte{0x1e}, Payload: tado.TLV{Tag: "40a0", Val: []byte{56}}.Encode()}
	d.handleFrame(zoneRelayFrame(t, sender, target, answer, 0x30, 800), true)
	for try := 1; try <= 4; try++ {
		popDispatch(t, d, emu, target.Serial)
		attempts := immediate.queuedAttempts()
		if len(attempts) != try || !attempts[try-1].NoBootstrap {
			t.Fatalf("try %d: attempts=%+v", try, attempts)
		}
		d.processCSLCompletion(radio.CSLCompletion{Action: attempts[try-1], Result: &cc1101.CSLTxResult{Sent: 23}})
	}
	if q := emu.Queue(target.Serial); len(q) != 1 || q[0].InFlight || q[0].Tries != 0 || len(d.dispatchQ) != 0 {
		t.Fatalf("queue=%+v dispatch=%v, want the relay waiting", q, d.dispatchQ)
	}
}

// TestZoneRelayNoAnchorFreesCommand: a command behind a relay that has no anchor
// does not wait with the relay for the next uplink.
func TestZoneRelayNoAnchorFreesCommand(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	d, emu, immediate, _, sender, target := newZoneRelayDaemon(t, now)
	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x30, 800), true)
	popDispatch(t, d, emu, target.Serial)
	if err := emu.EnqueueIdentify(target.Serial, 0); err != nil {
		t.Fatal(err)
	}
	d.processCSLCompletion(radio.CSLCompletion{Action: immediate.queuedAttempts()[0], Result: &cc1101.CSLTxResult{}, Err: cc1101.ErrCSLTxNoAnchor})
	popDispatch(t, d, emu, target.Serial)
	if a := immediate.queuedAttempts(); len(a) != 2 || a[1].NoBootstrap {
		t.Fatalf("attempts=%+v, want the relay again with the train allowed", a)
	}
}

// TestZoneRelayAnswerDispatchedAtOnce: the 2.04 and the 2.05 of a member go back
// to the sender of the push with no uplink of it.
func TestZoneRelayAnswerDispatchedAtOnce(t *testing.T) {
	for _, code := range []string{"2.04", "2.05"} {
		t.Run(code, func(t *testing.T) {
			now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
			d, emu, immediate, _, member, owner := newZoneRelayDaemon(t, now)
			answer := tado.CoAPReq{Type: "ACK", Code: code, MID: 0x2201, Token: []byte{0x01}}
			d.handleFrame(zoneRelayFrame(t, member, owner, answer, 0x30, 800), true)
			popDispatch(t, d, emu, owner.Serial)
			attempts := immediate.queuedAttempts()
			if len(attempts) != 1 || !attempts[0].ZoneRelay || !attempts[0].NoBootstrap {
				t.Fatalf("attempts=%+v, want one relay with no train", attempts)
			}
		})
	}
}

// TestZoneRelayRepeatSendsOnce: a copy of a push that is on its way to the target
// sends nothing more.
func TestZoneRelayRepeatSendsOnce(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	d, emu, immediate, _, sender, target := newZoneRelayDaemon(t, now)
	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x30, 800), true)
	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x31, 801), true)
	popDispatch(t, d, emu, target.Serial)
	d.handleFrame(zoneRelayFrame(t, sender, target, zonePush(0x2201, "5"), 0x32, 802), true)
	if n := len(immediate.queuedAttempts()); n != 1 || len(d.dispatchQ) != 0 || emu.Pending(target.Serial) != 1 {
		t.Fatalf("attempts=%d dispatch=%v pending=%d, want one attempt", n, d.dispatchQ, emu.Pending(target.Serial))
	}
}

// TestZoneFanOutDispatchedAtOnce: the copies that freedo sends to the other
// members of a zone go out with no uplink of them and with no train.
func TestZoneFanOutDispatchedAtOnce(t *testing.T) {
	now := time.Date(2026, 9, 23, 14, 21, 29, 0, time.UTC)
	cfg := defaultInstall.EmuConfig()
	cfg.Now = func() time.Time { return now }
	devices := defaultInstall.Devices[:3]
	cfg.Zones = map[int][]string{8: {devices[0].Serial, devices[1].Serial, devices[2].Serial}}
	emu := tado.NewEmu(cfg, tado.NewUnhandledLogger(io.Discard))
	immediate := newImmediateTestRadio(false, nil)
	immediate.cslQueue, immediate.accept = true, true
	d := newDaemon(defaultInstall, emu, immediate, false, "live")
	t.Cleanup(func() { close(d.done) })
	d.handleFrame(zoneFrame(t, &devices[0], defaultInstall.CoordinatorEUI(), zonePush(0x2201, "8"), 0x30, 800), true)
	if len(d.dispatchQ) != 2 || !d.dispatchDue[devices[1].Serial] || !d.dispatchDue[devices[2].Serial] {
		t.Fatalf("dispatch=%v, want the two other members", d.dispatchQ)
	}
	for _, target := range d.dispatchQ {
		d.dispatchQueued(emu, target)
	}
	attempts := immediate.queuedAttempts()
	if len(attempts) != 2 || !attempts[0].NoBootstrap || !attempts[1].NoBootstrap {
		t.Fatalf("attempts=%+v, want two copies with no train", attempts)
	}
}
