package radio

import (
	"strings"
	"testing"

	"freedo/cc1101"
	"freedo/tado"
)

// The bridge reports the length byte, the first 3 bytes, RSSI, LQI and FREQEST
// of a frame with a bad PHY CRC. The line shows the length byte, not the 3 bytes.
func TestLogCRCDropShowsTheBridgeRecord(t *testing.T) {
	out := captureLog(t)
	LogCRCDrop("csl ack", "office", &cc1101.RxFrame{
		Payload: []byte{0x42, 0xee, 0x17}, RSSIdBm: -100, LQI: 9, FreqEst: -13, HasFreqEst: true, WireLen: 29,
	})
	const want = "csl ack node=office: dropped CRC-failed frame len=29 rssi=-100.0 lqi=9 freqest=-13 head=42ee17\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Fatalf("line %q, want %q", out.String(), want)
	}
}

// A whole frame keeps its old line, with no FREQEST that the path did not report.
func TestLogCRCDropOfAWholeFrame(t *testing.T) {
	out := captureLog(t)
	LogCRCDrop("csl inbound", "", &cc1101.RxFrame{Payload: []byte{1, 2, 3, 4}, RSSIdBm: -80.5, LQI: 3})
	const want = "csl inbound: dropped CRC-failed frame len=4 rssi=-80.5 lqi=3 head=010203\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Fatalf("line %q, want %q", out.String(), want)
	}
}

// The record comes before the completion of its job. The host logs it with the
// node of that job and leaves the job pending.
func TestDrainLogsABadFrameWithTheNodeOfItsJob(t *testing.T) {
	out := captureLog(t)
	bridge := &queuedLiveBridge{orderedLiveBridge: &orderedLiveBridge{}}
	radio := &Live{br: bridge, cslPending: make(map[uint16]liveCSLPending)}
	radio.cslPending[7] = liveCSLPending{action: tado.Action{Node: "hall"}}
	bridge.events = []*cc1101.CSLQueueEvent{{BadFrame: &cc1101.CSLBadFrame{
		ID: 7, Window: cc1101.BadFrameFollow,
		Frame: &cc1101.RxFrame{Payload: []byte{0x69, 0xec, 0x01}, RSSIdBm: -90, LQI: 12, FreqEst: 4, HasFreqEst: true, WireLen: 61},
	}}}
	more, err := radio.drainCSL()
	if err != nil || !more {
		t.Fatalf("more=%t err=%v", more, err)
	}
	const want = "csl follow node=hall: dropped CRC-failed frame len=61 rssi=-90.0 lqi=12 freqest=4 head=69ec01\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Fatalf("line %q, want %q", out.String(), want)
	}
	if _, ok := radio.cslPending[7]; !ok {
		t.Fatal("the record removed the pending job")
	}
	if strings.Contains(out.String(), "unknown id") {
		t.Fatal("the record was read as a completion")
	}
}
