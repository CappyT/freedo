package cc1101

import (
	"strings"
	"testing"
)

// devkitPort is a linkPort behind the auto-reset circuit of an ESP32 DevKit:
// RTS alone pulls EN low, and IO0 is low while DTR alone is asserted. The lines
// start asserted, as the kernel leaves them after the open. A reset that ends
// with IO0 low boots the ROM loader, which does not answer the bridge protocol.
type devkitPort struct {
	*linkPort
	dtr, rts    bool
	appBoots    int
	loaderBoots int
}

func newDevkitPort(answers func(appBoots int) bool) *devkitPort {
	d := &devkitPort{dtr: true, rts: true}
	d.linkPort = &linkPort{reply: func(p *linkPort, request []byte) {
		if request[1] == cmdPing && p.currentBaud() == DefaultBaud && answers(d.appBoots) {
			p.feed(autoAckResponse(0, []byte("CC1101BRIDGE v2.11 (0.4.0)")))
		}
	}}
	return d
}

func (d *devkitPort) SetDTR(on bool) error { d.set(on, d.rts); return nil }
func (d *devkitPort) SetRTS(on bool) error { d.set(d.dtr, on); return nil }

func (d *devkitPort) set(dtr, rts bool) {
	inReset := d.rts && !d.dtr
	d.dtr, d.rts = dtr, rts
	if inReset && !(d.rts && !d.dtr) {
		if d.dtr && !d.rts {
			d.loaderBoots++
		} else {
			d.appBoots++
		}
	}
}

// A firmware that hangs stays silent at both rates until a reset. The open
// pulses EN through RTS with DTR released, so the ESP32 boots its application,
// and probes again.
func TestSilentBridgeAnswersAfterAHardReset(t *testing.T) {
	p := newDevkitPort(func(appBoots int) bool { return appBoots > 0 })
	b, err := attach(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.appBoots != 1 || p.loaderBoots != 0 || !b.HardReset() {
		t.Fatalf("app boots %d, loader boots %d, hard reset %v: want one application boot", p.appBoots, p.loaderBoots, b.HardReset())
	}
	// DTR alone would hold IO0 low, and a later brown-out would boot the loader.
	if p.dtr || p.rts {
		t.Fatalf("DTR %v RTS %v after the reset: want both released", p.dtr, p.rts)
	}
}

func TestDeadBridgeGetsOneHardReset(t *testing.T) {
	p := newDevkitPort(func(int) bool { return false })
	_, err := attach(p, 0)
	if err == nil || !strings.Contains(err.Error(), "does not answer at") {
		t.Fatalf("attach err = %v, want the bridge that does not answer", err)
	}
	if p.appBoots != 1 || p.loaderBoots != 0 {
		t.Fatalf("app boots %d, loader boots %d: want one application boot", p.appBoots, p.loaderBoots)
	}
}

func TestAnsweringBridgeGetsNoReset(t *testing.T) {
	p := newDevkitPort(func(int) bool { return true })
	b, err := attach(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.appBoots != 0 || p.loaderBoots != 0 || b.HardReset() || !p.dtr || !p.rts {
		t.Fatalf("boots %d/%d, hard reset %v, DTR %v RTS %v: an answering bridge keeps its lines",
			p.appBoots, p.loaderBoots, b.HardReset(), p.dtr, p.rts)
	}
}
