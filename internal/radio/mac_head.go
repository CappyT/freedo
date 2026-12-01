package radio

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"

	"freedo/tado"
)

// macAddr is an 802.15.4 address as the first bytes of a frame hold it. A frame
// with a bad CRC can have bad header bytes, so the parser reports what it reads
// and never refuses a frame.
type macAddr struct {
	present bool   // the frame control says that the frame has the address
	wire    []byte // 2 or 8 bytes in air order; nil when the head ends before it or the mode is reserved
}

// macHead is the part of an 802.15.4 header that names a frame: its sequence number and its two addresses.
type macHead struct {
	hasSeq   bool
	seq      byte
	dst, src macAddr
}

// parseMACHead reads the frame control, the sequence number and the addresses of
// an 802.15.4 header from the first bytes of a frame. The frame control picks the
// fields (IEEE 802.15.4-2015 section 7.2.1): the sequence number is absent when
// the version is 2 and bit 8 is set, and the PAN IDs follow the address modes and the
// PAN ID compression bit (table 7-2 for version 2, intra-PAN for versions 0 and 1).
// A head with fewer than 2 bytes has no frame control and gives no field. Types 4 to 7 of the
// frame control (multipurpose, fragment, extended) have another layout: their addresses read as
// unknown. On a secured frame (bit 3) the bytes from offset secureFrom are ciphertext. An
// extended source that starts at offset 11, where a Data frame has it, ends in the 3 bytes that
// every node shares, so the parser gives its first 5 bytes and tado.EUISuffix, as tado.Frame.SrcEUI
// does. Any other address that reaches the ciphertext reads as unknown.
func parseMACHead(head []byte) macHead {
	var h macHead
	if len(head) < 2 {
		return h
	}
	fcf := uint16(head[0]) | uint16(head[1])<<8
	secured := fcf&(1<<3) != 0
	compress := fcf&(1<<6) != 0
	dstMode := byte(fcf >> 10 & 3)
	version := byte(fcf >> 12 & 3)
	suppressSeq := version == 2 && fcf&(1<<8) != 0
	srcMode := byte(fcf >> 14 & 3)
	h.dst.present = dstMode != 0
	h.src.present = srcMode != 0
	if fcf&7 > 3 {
		return h
	}
	var dstPAN, srcPAN bool
	switch version {
	case 0, 1:
		dstPAN = dstMode != 0
		srcPAN = srcMode != 0 && !compress
	case 2:
		switch {
		case dstMode == 0 && srcMode == 0:
			dstPAN = compress
		case dstMode == 0:
			srcPAN = !compress
		case srcMode == 0:
			dstPAN = !compress
		case dstMode == 3 && srcMode == 3:
			dstPAN = !compress
		default:
			dstPAN = true
			srcPAN = !compress
		}
	default:
		// Version 3 is reserved: the layout is unknown.
		return h
	}
	pos := 2
	if !suppressSeq {
		if len(head) <= pos {
			return h
		}
		h.hasSeq, h.seq = true, head[pos]
		pos++
	}
	take := func(a *macAddr, mode byte, pan bool) bool {
		if pan {
			pos += 2
		}
		size := 0
		switch mode {
		case 2:
			size = 2
		case 3:
			size = 8
		default:
			return mode == 0
		}
		start := pos
		pos += size
		if len(head) < pos {
			return false
		}
		switch {
		case !secured || pos <= secureFrom:
			a.wire = head[start:pos]
		case start == dataSrcAt && size == 8:
			a.wire = append(append([]byte(nil), head[start:secureFrom]...), tado.EUISuffix...)
		}
		return true
	}
	if take(&h.dst, dstMode, dstPAN) {
		take(&h.src, srcMode, srcPAN)
	}
	return h
}

// secureFrom is the offset of the first ciphertext byte of a secured frame: the header that
// the CCM* tag covers is 16 bytes long (tado.Frame). dataSrcAt is the offset of the source
// address of a Data frame with 2 extended addresses and no PAN ID.
const (
	secureFrom = 16
	dataSrcAt  = 11
)

// macPeer is a node whose address the host knows: the job target and the bridge.
type macPeer struct {
	eui  []byte // 8 bytes in air order
	name string
}

// String prints a short address as 4 hex digits, as the logs print a node short,
// and an extended address as the 16 hex digits of its air order, as the daemon prints an EUI at start.
func (a macAddr) String() string {
	switch len(a.wire) {
	case 2:
		return fmt.Sprintf("%02x%02x", a.wire[1], a.wire[0])
	case 8:
		return hex.EncodeToString(a.wire)
	}
	return "?"
}

// name returns the name of the peer that has this address. A short address is the first
// 2 bytes of the EUI of a node.
func (a macAddr) name(peers []macPeer) string {
	n := len(a.wire)
	if n == 0 {
		return ""
	}
	for _, p := range peers {
		if p.name != "" && len(p.eui) >= n && bytes.Equal(p.eui[:n], a.wire) {
			return p.name
		}
	}
	return ""
}

// describeMACHead is the part of a bad-CRC log line that names the frame: seq, src and dst
// with the node of each address that peers know. It is empty when the head has no frame control.
func describeMACHead(head []byte, peers []macPeer) string {
	if len(head) < 2 {
		return ""
	}
	h := parseMACHead(head)
	var b strings.Builder
	if h.hasSeq {
		fmt.Fprintf(&b, " seq=%02x", h.seq)
	}
	for _, f := range []struct {
		key  string
		addr macAddr
	}{{"src", h.src}, {"dst", h.dst}} {
		if !f.addr.present {
			continue
		}
		fmt.Fprintf(&b, " %s=%s", f.key, f.addr)
		if name := f.addr.name(peers); name != "" {
			fmt.Fprintf(&b, " %s_node=%s", f.key, name)
		}
	}
	return b.String()
}

// macPeers lists the nodes that a bad-CRC record of this job can name: the target of the
// job, which sent the Enhanced ACK, and the bridge, which every device writes to.
func (r *Live) macPeers(action tado.Action) []macPeer {
	peers := []macPeer{{eui: r.coordinator, name: "bridge"}}
	if len(action.Bytes) >= 11 && action.Node != "" {
		peers = append(peers, macPeer{eui: action.Bytes[3:11], name: action.Node})
	}
	return peers
}
