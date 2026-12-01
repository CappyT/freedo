package cc1101

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrBadFrameReportsUnsupported means the bridge firmware does not know CMD_BADFRAMES.
var ErrBadFrameReportsUnsupported = errors.New("bridge firmware does not report bad-CRC frames")

// cslQueueBadFrame is the type byte of a bad frame record in a CSLQUEUE poll reply.
const cslQueueBadFrame = 2

const badFrameRecordLen = 11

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
// as received, and Payload is the first 3 bytes after it. The firmware keeps
// at most 4 records per window and job.
type CSLBadFrame struct {
	ID     uint16
	Window BadFrameWindow
	Frame  *RxFrame
}

// SetBadFrameReports asks the firmware to put a record of each bad-CRC frame of
// a queued job in the CSLQUEUE poll, ahead of the completion of that job. The
// request is [enable 0|1] and the firmware echoes the byte. The firmware starts
// with the records off and a reset turns them off again, so the host sends the
// switch at every start. It accepts the request while the chip is unconfigured.
func (b *Bridge) SetBadFrameReports(on bool) error {
	payload := []byte{0}
	if on {
		payload[0] = 1
	}
	status, data, err := b.req(cmdBadFrames, payload, func(status byte, data []byte) bool {
		return (status == 0 && len(data) == 1) || parserReject(status)
	})
	if err != nil {
		return err
	}
	switch {
	case status == statusBadCmd:
		return ErrBadFrameReportsUnsupported
	case status != 0:
		return fmt.Errorf("bad frame reports status 0x%02x", status)
	case data[0] != payload[0]:
		return fmt.Errorf("bad frame reports reply %x does not echo the request %x", data, payload)
	}
	return nil
}

// parseBadFrame decodes the poll record
// [2][id u16 BE][window][length byte][3 bytes][rssi][lqi][freqest], or nil.
func parseBadFrame(data []byte) *CSLBadFrame {
	if len(data) != badFrameRecordLen || data[0] != cslQueueBadFrame || data[3] > byte(BadFrameFollow) {
		return nil
	}
	return &CSLBadFrame{
		ID:     binary.BigEndian.Uint16(data[1:3]),
		Window: BadFrameWindow(data[3]),
		Frame: &RxFrame{
			Payload:    append([]byte(nil), data[5:8]...),
			RSSIdBm:    rssiDBm(data[8]),
			LQI:        data[9] & 0x7F,
			FreqEst:    s8(data[10]),
			HasFreqEst: true,
			WireLen:    int(data[4]),
		},
	}
}
