package daemon

import (
	"bytes"
	"encoding/hex"
	"log"
	"os"
	"strings"
	"testing"

	"freedo/tado"
)

// TestRefusedTimerWriteReachesTheDaemonLog: the node that answers the write of
// an overlay 4.02 gets a warning in the daemon log, which the add-on prints.
func TestRefusedTimerWriteReachesTheDaemonLog(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, _ := newWindowDaemon(t, in, clock, nil)
	wire := mustResolve(t, "VA1000000005").WireEUI()
	target := hex.EncodeToString(wire)

	v, err := d.do(func(e *tado.EmuState) (any, error) {
		if err := e.EnqueueBoost(target, 10, true); err != nil {
			return nil, err
		}
		actions, ok, err := e.NextQueuedDownlink(target)
		if err != nil || !ok || len(actions) == 0 {
			t.Fatalf("no write on the air: ok=%t err=%v", ok, err)
		}
		return actions[0].Bytes, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sent, err := tado.ParseData(in.NetworkKey(), v.([]byte))
	if err != nil {
		t.Fatal(err)
	}
	req := tado.ParseApp(sent.Plaintext).CoAP
	ack, err := tado.BuildCoAPAck("4.02", req.MID, req.Token, nil, wire, in.CoordinatorEUI(), 5683, 4005)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := tado.BuildData(in.NetworkKey(), 0x31, in.CoordinatorEUI(), wire[:5], tado.WrapAppPayload(ack, 901, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.do(func(*tado.EmuState) (any, error) { d.handleFrame(frame.Bytes(), true); return nil, nil }); err != nil {
		t.Fatal(err)
	}

	line := logs.String()
	for _, want := range []string{"warning: zone 10:", "answered 4.02", "boost write", "stale zone table", "overlay timer closed"} {
		if !strings.Contains(line, want) {
			t.Errorf("daemon log %q lacks %q", line, want)
		}
	}
}
