package cc1101

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrBadFrameReportsUnsupported means the bridge firmware does not know CMD_BADFRAMES.
var ErrBadFrameReportsUnsupported = errors.New("bridge firmware does not report bad-CRC frames")

// The two type bytes of a bad frame record in a CSLQUEUE poll reply. Type 2 keeps the
// 3 bytes after the length byte. Type 3 keeps up to badFrameHeadMax of them.
const (
	cslQueueBadFrame     = 2
	cslQueueBadFrameHead = 3
)

const (
	badFrameRecordLen = 11
	// badFrameHeadMax is the longest 802.15.4 header: FCF 2, sequence 1, 2 PAN IDs of 2
	// and 2 extended addresses of 8.
	badFrameHeadMax = 23
	// badFrameHeadFixed is the type 3 record without its head: type, id, window, length
	// byte, head length, RSSI, LQI and FREQEST.
	badFrameHeadFixed = 9
)

// The levels of CMD_BADFRAMES. A firmware before level 2 answers statusBadArgs to it.
const (
	badFrameLevelShort = 1
	badFrameLevelHead  = 2
)

// BadFrameWindow is the receive window of a job in which the bridge saw a frame.
type BadFrameWindow byte

const (
	BadFrameACK    BadFrameWindow = 0 // the ACK window after the Data frame
	BadFrameFollow BadFrameWindow = 1 // the follow window after the ACK
)

func (w BadFrameWindow) String() string {
	switch w {
	case BadFrameACK:
		return "ack"
	case BadFrameFollow:
		return "follow"
	}
	return fmt.Sprintf("window%d", byte(w))
}

// CSLBadFrame is the record of one frame that a queued job received with a
// failed PHY CRC. Frame holds the first bytes only: WireLen is the length byte
// as received, and Payload is the first bytes after it: 3 for a firmware at
// level 1 (Head false), up to 23 for level 2 (Head true), or fewer when the
// frame is shorter. The firmware keeps at most 4 records per window and job.
type CSLBadFrame struct {
	ID     uint16
	Window BadFrameWindow
	Head   bool
	Frame  *RxFrame
}

// SetBadFrameReports asks the firmware to put a record of each bad-CRC frame of
// a queued job in the CSLQUEUE poll, ahead of the completion of that job. The
// request is [level] and the firmware echoes the byte. The firmware starts
// with the records off and a reset turns them off again, so the host sends the
// switch at every start. It accepts the request while the chip is unconfigured.
// With on, the host asks for level 2 (the record of type 3). A firmware from
// before it refuses the byte with statusBadArgs and the host asks for level 1,
// the 3 byte record of type 2.
func (b *Bridge) SetBadFrameReports(on bool) error {
	if !on {
		_, err := b.setBadFrameLevel(0)
		return err
	}
	refused, err := b.setBadFrameLevel(badFrameLevelHead)
	if refused {
		_, err = b.setBadFrameLevel(badFrameLevelShort)
	}
	return err
}

// setBadFrameLevel reports refused when the firmware answers statusBadArgs.
func (b *Bridge) setBadFrameLevel(level byte) (refused bool, err error) {
	payload := []byte{level}
	status, data, err := b.req(cmdBadFrames, payload, func(status byte, data []byte) bool {
		return (status == 0 && len(data) == 1) || parserReject(status)
	})
	if err != nil {
		return false, err
	}
	switch {
	case status == statusBadCmd:
		return false, ErrBadFrameReportsUnsupported
	case status == statusBadArgs:
		return true, fmt.Errorf("bad frame reports level %d refused", level)
	case status != 0:
		return false, fmt.Errorf("bad frame reports status 0x%02x", status)
	case data[0] != level:
		return false, fmt.Errorf("bad frame reports reply %x does not echo the request %x", data, payload)
	}
	return false, nil
}

// parseBadFrame decodes the poll record of type 2,
// [2][id u16 BE][window][length byte][3 bytes][rssi][lqi][freqest], or of type 3,
// [3][id u16 BE][window][length byte][n][n bytes][rssi][lqi][freqest] with n up to
// badFrameHeadMax, or nil. Each type has its exact length.
func parseBadFrame(data []byte) *CSLBadFrame {
	var head, tail []byte
	switch {
	case len(data) == badFrameRecordLen && data[0] == cslQueueBadFrame:
		head, tail = data[5:8], data[8:]
	case len(data) >= badFrameHeadFixed && data[0] == cslQueueBadFrameHead:
		n := int(data[5])
		if n > badFrameHeadMax || len(data) != badFrameHeadFixed+n {
			return nil
		}
		head, tail = data[6:6+n], data[6+n:]
	default:
		return nil
	}
	if data[3] > byte(BadFrameFollow) {
		return nil
	}
	return &CSLBadFrame{
		ID:     binary.BigEndian.Uint16(data[1:3]),
		Window: BadFrameWindow(data[3]),
		Head:   data[0] == cslQueueBadFrameHead,
		Frame: &RxFrame{
			Payload:    append([]byte(nil), head...),
			RSSIdBm:    rssiDBm(tail[0]),
			LQI:        tail[1] & 0x7F,
			FreqEst:    s8(tail[2]),
			HasFreqEst: true,
			WireLen:    int(data[4]),
		},
	}
}
