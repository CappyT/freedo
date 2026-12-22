package cc1101

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// The firmware update over the link in use. firmware/cc1101_bridge/ota.h describes the
// requests and the trial of a new image.
const (
	flashBegin = 1
	flashData  = 2
	flashEnd   = 3

	flashBlock = 1008
	flashTries = 5
	// flashMagic is the first byte of an ESP32 application image.
	flashMagic = 0xE9
)

// flashBackWait is the time the bridge has to answer after its restart.
const flashBackWait = 60 * time.Second

// flashRetryWait leaves a lost Wi-Fi connection the time to come back. Tests shorten it.
var flashRetryWait = tcpRedialEvery

// ErrNoFlash means that the firmware of the bridge is older than the update over the link.
var ErrNoFlash = errors.New("the firmware of the bridge cannot update itself: flash it over USB once")

// ImageBanner reads the PING banner that a firmware image answers with. An image that this
// host cannot work with is an error.
func ImageBanner(image []byte) (string, error) {
	i := bytes.Index(image, []byte(bannerPrefix+" v"))
	if len(image) == 0 || image[0] != flashMagic || i < 0 {
		return "", errors.New("not an application image of the bridge firmware")
	}
	end := bytes.IndexByte(image[i:min(i+128, len(image))], 0)
	if end < 0 {
		return "", errors.New("the bridge firmware image has a damaged banner")
	}
	b := Bridge{banner: string(image[i : i+end])}
	return b.banner, b.checkFirmware()
}

// Flash writes a firmware image to the bridge, which checks it and restarts on it, and waits
// until the new firmware answers. The new image stays only after Configure ran on it. The
// caller does that before Close: the next Open can reset a bridge on USB, and a reset ends the
// trial of the image. progress gets the number of bytes written.
func (b *Bridge) Flash(image []byte, progress func(done int)) error {
	banner, err := ImageBanner(image)
	if err != nil {
		return err
	}
	// The bridge would refuse the image of another chip only after the whole transfer.
	if want, got := BannerChip(b.banner), BannerChip(banner); want != got {
		return fmt.Errorf("the image is for %s, and the bridge runs on %s", chipLabel(got), chipLabel(want))
	}
	sum := sha256.Sum256(image)
	begin := binary.BigEndian.AppendUint32([]byte{flashBegin}, uint32(len(image)))
	if err := b.flashStep(append(begin, sum[:]...), 0); err != nil {
		return fmt.Errorf("start the firmware update: %w", err)
	}
	for off := 0; off < len(image); {
		block := image[off:min(off+flashBlock, len(image))]
		req := binary.BigEndian.AppendUint32([]byte{flashData}, uint32(off))
		off += len(block)
		if err := b.flashStep(append(req, block...), off); err != nil {
			return fmt.Errorf("write the firmware up to byte %d: %w", off, err)
		}
		if progress != nil {
			progress(off)
		}
	}
	// The bridge restarts after the reply, so a lost one cannot be asked for again. The
	// banner after the restart tells the result.
	err = b.flashOnce([]byte{flashEnd}, len(image))
	if err != nil && !errors.Is(err, ErrLinkFault) {
		return fmt.Errorf("check the firmware image: %w", err)
	}
	for end := time.Now().Add(flashBackWait); ; {
		time.Sleep(2 * flashRetryWait)
		b.owed = nil
		err := b.probe()
		if err == nil && b.banner == banner {
			return nil
		}
		if !time.Now().Before(end) {
			if err != nil {
				return fmt.Errorf("the bridge did not come back: %w", err)
			}
			return fmt.Errorf("the bridge came back with %s", b.banner)
		}
	}
}

// flashStep repeats a request whose reply was lost. The bridge takes a repeated block once.
func (b *Bridge) flashStep(payload []byte, want int) error {
	var err error
	for range flashTries {
		if err = b.flashOnce(payload, want); !errors.Is(err, ErrLinkFault) {
			return err
		}
		time.Sleep(flashRetryWait)
	}
	return err
}

func (b *Bridge) flashOnce(payload []byte, want int) error {
	status, _, err := b.reqRadio(cmdFlash, payload, func(status byte, data []byte) bool {
		return len(data) == 4 && (status != 0 || int(binary.BigEndian.Uint32(data)) == want)
	})
	switch {
	case err != nil:
		return err
	case status == statusBadCmd:
		return ErrNoFlash
	case status != 0:
		return fmt.Errorf("the bridge refused it: status 0x%02x", status)
	}
	return nil
}
