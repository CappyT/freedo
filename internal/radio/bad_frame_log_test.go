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

// A head record names the sender and the receiver of the frame. The job target and the
// bridge get a node. A header that a bit error damaged still gets its line.
func TestDrainLogsTheAddressesOfAHeadRecord(t *testing.T) {
	job := concat([]byte{0x69, 0xec, 0x30}, testDevice, []byte{0x11, 0x22, 0x33, 0x44, 0x55})
	for name, tc := range map[string]struct {
		id   uint16
		head []byte
		want string
	}{
		"enhanced ack": {
			7, concat([]byte{0x42, 0xee, 0x17}, testBridge, testDevice, []byte{0x04, 0x0d}),
			"csl ack node=hall: dropped CRC-failed frame len=29 seq=17 src=a1b2c3d4e5c51b00 src_node=hall dst=1122334455c51b00 dst_node=bridge rssi=-100.0 lqi=9 freqest=-13 head=42ee17\n",
		},
		"data frame of another node": {
			7, concat([]byte{0x79, 0xec, 0xa8}, testBridge, []byte{1, 2, 3, 4, 5, 6, 7, 8}),
			"csl ack node=hall: dropped CRC-failed frame len=29 seq=a8 src=0102030405c51b00 dst=1122334455c51b00 dst_node=bridge rssi=-100.0 lqi=9 freqest=-13 head=79eca8\n",
		},
		"damaged header": {
			7, concat([]byte{0x79, 0xe4, 0xa8}, testBridge),
			"csl ack node=hall: dropped CRC-failed frame len=29 seq=a8 src=? dst=? rssi=-100.0 lqi=9 freqest=-13 head=79e4a8\n",
		},
		"unknown job": {
			8, concat([]byte{0x42, 0xee, 0x17}, testBridge, testDevice),
			"csl ack: dropped CRC-failed frame len=29 seq=17 src=a1b2c3d4e5c51b00 dst=1122334455c51b00 dst_node=bridge rssi=-100.0 lqi=9 freqest=-13 head=42ee17\n",
		},
	} {
		out := captureLog(t)
		bridge := &queuedLiveBridge{orderedLiveBridge: &orderedLiveBridge{}}
		radio := &Live{br: bridge, coordinator: testBridge, cslPending: make(map[uint16]liveCSLPending)}
		radio.cslPending[7] = liveCSLPending{action: tado.Action{Node: "hall", Bytes: job}}
		bridge.events = []*cc1101.CSLQueueEvent{{BadFrame: &cc1101.CSLBadFrame{
			ID: tc.id, Window: cc1101.BadFrameACK, Head: true,
			Frame: &cc1101.RxFrame{Payload: tc.head, RSSIdBm: -100, LQI: 9, FreqEst: -13, HasFreqEst: true, WireLen: 29},
		}}}
		if more, err := radio.drainCSL(); err != nil || !more {
			t.Fatalf("%s: more=%t err=%v", name, more, err)
		}
		if !strings.HasSuffix(out.String(), tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, out.String(), tc.want)
		}
	}
}
