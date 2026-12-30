package cc1101

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrLBTUnsupported means the bridge firmware does not know CMD_LBT.
var ErrLBTUnsupported = errors.New("bridge firmware has no listen-before-talk switch")

// LBT is the listen-before-talk setting of the firmware. With Enabled, the
// firmware listens before the first frame of a CSL job and sends nothing while
// the level is above ThresholdDBm. It answers such a job with the status
// ST_CSL_TX_BUSY, which is ErrCSLTxBusy.
type LBT struct {
	Enabled      bool
	ThresholdDBm int8
}

// SetLBT sets the switch and the threshold. The request is [enable 0|1,
// threshold int8 dBm] and the firmware echoes both bytes. It accepts the
// request while the chip is unconfigured.
func (b *Bridge) SetLBT(l LBT) error {
	payload := []byte{0, byte(l.ThresholdDBm)}
	if l.Enabled {
		payload[0] = 1
	}
	status, data, err := b.req(cmdLBT, payload, func(status byte, data []byte) bool {
		return (status == 0 && len(data) == 2) || parserReject(status)
	})
	if err != nil {
		return err
	}
	switch {
	case status == statusBadCmd:
		return ErrLBTUnsupported
	case status != 0:
		return fmt.Errorf("LBT status 0x%02x", status)
	case !bytes.Equal(data, payload):
		return fmt.Errorf("LBT reply %x does not echo the request %x", data, payload)
	}
	return nil
}

// ErrLBTCountsUnsupported means the bridge firmware takes CMD_LBT but does not
// count the causes of a busy channel.
var ErrLBTCountsUnsupported = errors.New("bridge firmware has no listen-before-talk counts")

// LBTLevelEdgesDBm are the upper edges of the level buckets. The last bucket has none.
var LBTLevelEdgesDBm = [LBTLevelBuckets - 1]int{-100, -96, -92, -88, -84, -80, -70}

// LBTLevelBuckets is the number of level buckets of a histogram.
const LBTLevelBuckets = 8

// LBTCounts says why the listen before talk held transmissions back, since the
// last reset of the bridge. Clear, Level and Sync count listens, and a job has up
// to 3. FIFO, Refused and Window count first frames that did not go out. Carrier
// is the part of Refused with the carrier sense bit of the chip set.
type LBTCounts struct {
	Clear         uint32                  `json:"clear"`
	Level         uint32                  `json:"level"`
	Sync          uint32                  `json:"sync"`
	FIFO          uint32                  `json:"fifo"`
	Refused       uint32                  `json:"refused"`
	Carrier       uint32                  `json:"carrier"`
	Window        uint32                  `json:"window"`
	ListenLevels  [LBTLevelBuckets]uint32 `json:"listenLevels"`
	RefusedLevels [LBTLevelBuckets]uint32 `json:"refusedLevels"`
}

const lbtCountsLen = 4 * (7 + 2*LBTLevelBuckets)

// LBTCounts reads the counts with an empty CMD_LBT. A firmware without them
// refuses the length. The parser gives the same answer when a bit of the length
// flipped on the way, so only a second refusal counts.
func (b *Bridge) LBTCounts() (LBTCounts, error) {
	accept := func(status byte, data []byte) bool {
		return (status == 0 && len(data) == lbtCountsLen) || parserReject(status)
	}
	status, data, err := b.req(cmdLBT, nil, accept)
	if err == nil && parserReject(status) {
		status, data, err = b.req(cmdLBT, nil, accept)
	}
	switch {
	case err != nil:
		return LBTCounts{}, err
	case status == statusBadLen, status == statusBadCmd:
		return LBTCounts{}, ErrLBTCountsUnsupported
	case status != 0:
		return LBTCounts{}, fmt.Errorf("LBT counts status 0x%02x", status)
	}
	var c LBTCounts
	if _, err := binary.Decode(data, binary.BigEndian, &c); err != nil {
		return LBTCounts{}, fmt.Errorf("LBT counts: %w", err)
	}
	return c, nil
}
