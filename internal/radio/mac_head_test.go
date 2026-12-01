package radio

import (
	"bytes"
	"testing"
)

// Synthetic addresses in air order. Every node ends in the 3 bytes that all nodes share.
var (
	testBridge = []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0xc5, 0x1b, 0x00}
	testDevice = []byte{0xa1, 0xb2, 0xc3, 0xd4, 0xe5, 0xc5, 0x1b, 0x00}
)

func concat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

func TestDescribeMACHead(t *testing.T) {
	peers := []macPeer{{eui: testBridge, name: "bridge"}, {eui: testDevice, name: "Camera"}}
	for name, tc := range map[string]struct {
		head []byte
		want string
	}{
		// FCF 0x79ec: Data, secured, AR, PAN ID compression, extended addresses, version 2.
		// Table 7-2 has no PAN ID here. The last 3 bytes of the source of a secured Data frame
		// are encrypted, so the node is found by the first 5.
		"data frame to the bridge": {
			concat([]byte{0x79, 0xec, 0xa8}, testBridge, []byte{0xa1, 0xb2, 0xc3, 0xd4, 0xe5, 0x0d, 0x4e, 0xef}),
			" seq=a8 src=a1b2c3d4e50d4eef src_node=Camera dst=1122334455c51b00 dst_node=bridge",
		},
		"enhanced ack": {
			concat([]byte{0x42, 0xee, 0x17}, testBridge, testDevice, []byte{0x04, 0x0d}),
			" seq=17 src=a1b2c3d4e5c51b00 src_node=Camera dst=1122334455c51b00 dst_node=bridge",
		},
		"unknown sender": {
			concat([]byte{0x79, 0xec, 0x01}, testBridge, []byte{1, 2, 3, 4, 5, 6, 7, 8}),
			" seq=01 src=0102030405060708 dst=1122334455c51b00 dst_node=bridge",
		},
		// Version 2, short addresses, compression: the destination PAN ID only.
		"short addresses of version 2": {
			[]byte{0x41, 0xa8, 0x05, 0x34, 0x12, 0x01, 0x02, 0x03, 0x04},
			" seq=05 src=0403 dst=0201",
		},
		// Version 0, no compression: both PAN IDs.
		"short addresses of version 0": {
			[]byte{0x01, 0x88, 0x07, 0x34, 0x12, 0x01, 0x02, 0x34, 0x12, 0x03, 0x04},
			" seq=07 src=0403 dst=0201",
		},
		// Version 2, extended addresses, no compression: the destination PAN ID only.
		"extended addresses with a PAN ID": {
			concat([]byte{0x09, 0xec, 0x09, 0x34, 0x12}, testBridge, testDevice),
			" seq=09 src=a1b2c3d4e5c51b00 src_node=Camera dst=1122334455c51b00 dst_node=bridge",
		},
		// Version 2 with the sequence number suppressed (bit 8).
		"no sequence number": {
			concat([]byte{0x69, 0xed}, testBridge, testDevice),
			" src=a1b2c3d4e5c51b00 src_node=Camera dst=1122334455c51b00 dst_node=bridge",
		},
		"only the destination": {
			concat([]byte{0x69, 0x2c, 0x02}, testBridge),
			" seq=02 dst=1122334455c51b00 dst_node=bridge",
		},
		// A bad CRC can corrupt the header: the parser prints what it reads and a ? for the rest.
		"reserved destination mode": {
			concat([]byte{0x79, 0xe4, 0xa8}, testBridge, testDevice),
			" seq=a8 src=? dst=?",
		},
		"reserved version": {
			concat([]byte{0x79, 0xfc, 0xa8}, testBridge, testDevice),
			" src=? dst=?",
		},
		"head ends in the destination": {[]byte{0x79, 0xec, 0xa8, 0x11, 0x22, 0x33}, " seq=a8 src=? dst=?"},
		"head ends in the source": {
			concat([]byte{0x79, 0xec, 0xa8}, testBridge, []byte{0xa1, 0xb2}),
			" seq=a8 src=? dst=1122334455c51b00 dst_node=bridge",
		},
		"head is the frame control": {[]byte{0x79, 0xec}, " src=? dst=?"},
		"head is one byte":          {[]byte{0x79}, ""},
		"no head":                   {nil, ""},
	} {
		if got := describeMACHead(tc.head, peers); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
}

// A head shorter than a field cannot panic, whatever the frame control says.
func TestDescribeMACHeadNeverReadsPastTheHead(t *testing.T) {
	for fcf := 0; fcf < 1<<16; fcf++ {
		full := make([]byte, 40)
		full[0], full[1] = byte(fcf), byte(fcf>>8)
		for n := 0; n <= 25; n++ {
			describeMACHead(full[:n], nil)
		}
	}
}
