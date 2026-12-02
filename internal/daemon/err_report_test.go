package daemon

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"freedo/tado"
)

// TestErrReportLogged: the payload of PUT d/<serial>/err reaches the log, tags
// and hex, once for each MID.
func TestErrReportLogged(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, _ := newAlertDaemon(t, in, clock)
	put := tado.CoAPReq{
		Type: "CON", Code: "0.03", MID: 0x6301, Token: []byte{0x01}, Path: []string{"d", "RU1000000001", "err"},
		Options: []tado.CoAPOption{{Num: 12, Val: []byte{42}}},
		Payload: append(faultWord(0x800004).Encode(), tado.TLV{Tag: "1010", Val: []byte{0x01, 0x02}}.Encode()...),
	}
	feed(t, d, in, "RU1000000001", false, put)
	// A CoAP retransmission, 15 s later, gives no second line.
	clock.advance(15 * time.Second)
	feed(t, d, in, "RU1000000001", false, put)
	want := "hall PUT d/RU1000000001/err: 01a3=00800004 1010=0102"
	if _, err := d.do(func(*tado.EmuState) (any, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want a line with %q", logs.String(), want)
	}
	// A GET answer and a PUT of another resource are not err reports.
	deviceReport(t, d, in, "RU1000000001", "sen", 0x6302, battery(3300))
	if n := strings.Count(logs.String(), "PUT d/"); n != 1 {
		t.Errorf("%d PUT lines, want 1:\n%s", n, logs.String())
	}
}
