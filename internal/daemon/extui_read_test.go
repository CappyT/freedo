package daemon

import (
	"io"
	"testing"

	"freedo/internal/radio"
	"freedo/tado"
)

// TestExtuiReadAfterStartQueuesOneRead: with an armed radio the daemon queues a
// GET z/extui for a declared valve or wall thermostat, one per tick inside the
// spacing.
func TestExtuiReadAfterStartQueuesOneRead(t *testing.T) {
	cfg := defaultInstall.EmuConfig()
	emu := tado.NewEmu(cfg, tado.NewUnhandledLogger(io.Discard))
	d := newDaemon(defaultInstall, emu, newImmediateTestRadio(true, nil), false, "live")

	d.tickExtuiRead(emu)
	if len(d.dispatchQ) != 1 {
		t.Fatalf("dispatchQ = %v, want one read", d.dispatchQ)
	}
	queued := emu.Queue(d.dispatchQ[0])
	if len(queued) != 1 || queued[0].Desc != "get z/extui" {
		t.Fatalf("queued %+v, want one get z/extui", queued)
	}
	d.dispatchQ = nil
	d.tickExtuiRead(emu)
	if len(d.dispatchQ) != 0 {
		t.Fatalf("second tick queued %v, want none", d.dispatchQ)
	}
}

// TestExtuiReadNotQueuedInDryRun: a dry-run daemon queues no z/extui read.
func TestExtuiReadNotQueuedInDryRun(t *testing.T) {
	cfg := defaultInstall.EmuConfig()
	emu := tado.NewEmu(cfg, tado.NewUnhandledLogger(io.Discard))
	d := newDaemon(defaultInstall, emu, radio.NewMock(nil), true, "mock")

	d.tickExtuiRead(emu)
	if len(d.dispatchQ) != 0 {
		t.Fatalf("dry-run queued %v, want none", d.dispatchQ)
	}
	for _, dev := range defaultInstall.Devices {
		if q := emu.Queue(dev.Short()); len(q) != 0 {
			t.Fatalf("dry-run queued %+v for %s", q, dev.Serial)
		}
	}
}
