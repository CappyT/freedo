package cc1101

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"go.bug.st/serial"
)

// romPort is an ESP32 behind an auto-reset circuit. Its ROM loader answers after a reset with
// IO0 low, and its flash keeps what was there.
type romPort struct {
	linkPort
	dtr, rts bool
	loader   bool
	boots    int
	chip     uint32
	flash    []byte
	at, end  uint32
	damage   bool
	lastBaud int
}

func newROMPort() *romPort {
	return &romPort{dtr: true, rts: true, chip: romChipWord, flash: bytes.Repeat([]byte{0x5A}, flashSize)}
}

func (p *romPort) SetDTR(on bool) error { p.set(on, p.rts); return nil }
func (p *romPort) SetRTS(on bool) error { p.set(p.dtr, on); return nil }

func (p *romPort) lines(dtr, rts bool) error { p.set(dtr, rts); return nil }

func (p *romPort) set(dtr, rts bool) {
	inReset := p.rts && !p.dtr
	p.dtr, p.rts = dtr, rts
	if inReset && !(p.rts && !p.dtr) {
		// Both lines asserted release EN and IO0, so a line that changes alone boots the application.
		p.loader = dtr && !rts
		if !p.loader {
			p.boots++
		}
		// The change of the baud rate at the boot can look like the end of a frame.
		p.feed([]byte("ets Jul 29 2019 12:21:46\r\n\xc0"))
	}
}

func (p *romPort) SetMode(m *serial.Mode) error { p.lastBaud = m.BaudRate; return nil }

func (p *romPort) answer(op byte, value uint32, data []byte) {
	f := append([]byte{1, op}, binary.LittleEndian.AppendUint16(nil, uint16(len(data)+4))...)
	f = binary.LittleEndian.AppendUint32(f, value)
	f = append(append(f, data...), 0, 0, 0, 0)
	out := []byte{slipEnd}
	for _, b := range f {
		switch b {
		case slipEnd:
			out = append(out, slipEsc, slipEscEnd)
		case slipEsc:
			out = append(out, slipEsc, slipEscEsc)
		default:
			out = append(out, b)
		}
	}
	p.feed(append(out, slipEnd))
}

func (p *romPort) Write(raw []byte) (int, error) {
	if !p.loader {
		return len(raw), nil
	}
	f := raw[1 : len(raw)-1]
	f = bytes.ReplaceAll(f, []byte{slipEsc, slipEscEnd}, []byte{slipEnd})
	f = bytes.ReplaceAll(f, []byte{slipEsc, slipEscEsc}, []byte{slipEsc})
	op, d := f[1], f[8:]
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(d[4*i:]) }
	switch op {
	case romSync:
		for range 8 {
			p.answer(op, 0x20120707, nil)
		}
	case romReadReg:
		p.answer(op, p.chip, nil)
	case romFlashBegin:
		p.at, p.end = u(3), u(3)+u(0)
		for i := p.at; i < (p.end+0xFFF)&^0xFFF; i++ {
			p.flash[i] = 0xFF
		}
		p.answer(op, 0, nil)
	case romFlashData:
		copy(p.flash[p.at+u(1)*romBlock:], d[16:])
		if p.damage {
			p.flash[p.at] ^= 1
		}
		p.answer(op, 0, nil)
	case romFlashMD5:
		sum := md5.Sum(p.flash[u(0) : u(0)+u(1)])
		p.answer(op, 0, []byte(hex.EncodeToString(sum[:])))
	default:
		p.answer(op, 0, nil)
	}
	return len(raw), nil
}

// mergedImage is a 4 MB image with an application of two segments and a SHA-256.
func mergedImage() (file, app []byte) {
	text := append(bytes.Repeat([]byte{slipEnd, slipEsc, 3}, 700), "CC1101BRIDGE v2.11 (1.2.3)\x00"...)
	app = make([]byte, imageHeaderLen)
	app[0], app[1], app[23] = flashMagic, 2, 1
	for _, seg := range [][]byte{text, bytes.Repeat([]byte{9}, 100)} {
		app = binary.LittleEndian.AppendUint32(app, 0x3F400020)
		app = binary.LittleEndian.AppendUint32(app, uint32(len(seg)))
		app = append(app, seg...)
	}
	app = append(app, make([]byte, 16-len(app)%16)...)
	app = append(app, bytes.Repeat([]byte{0xAB}, 32)...)
	file = bytes.Repeat([]byte{0xFF}, flashSize)
	file[bootloaderAt], file[partitionsAt], file[bootSelectAt] = flashMagic, 0xAA, 1
	copy(file[applicationAt:], app)
	return file, app
}

func shortROMWaits(t *testing.T) {
	reply, erase, line, boot := romReplyWait, romEraseWait, romLinePause, romBootWait
	romReplyWait, romEraseWait, romLinePause, romBootWait = 300*time.Millisecond, 300*time.Millisecond, 0, 0
	t.Cleanup(func() { romReplyWait, romEraseWait, romLinePause, romBootWait = reply, erase, line, boot })
}

func TestReadFirmware(t *testing.T) {
	file, app := mergedImage()
	f, err := ReadFirmware(file)
	if err != nil {
		t.Fatal(err)
	}
	if !f.CanInstall() || !bytes.Equal(f.App, app) || f.Banner != "CC1101BRIDGE v2.11 (1.2.3)" {
		t.Fatalf("install=%v app=%d of %d bytes, banner=%q", f.CanInstall(), len(f.App), len(app), f.Banner)
	}
	if f, err = ReadFirmware(app); err != nil || f.CanInstall() {
		t.Fatalf("an application image: err=%v", err)
	}
	if err := f.Install("/dev/null", nil); !errors.Is(err, ErrNoBootloader) {
		t.Fatalf("an installation of it: %v", err)
	}
	file[applicationAt+imageHeaderLen+7] = 0xFF
	if _, err = ReadFirmware(file); err == nil {
		t.Fatal("a segment longer than the flash passes")
	}
}

func TestInstallKeepsTheSettings(t *testing.T) {
	shortROMWaits(t)
	file, app := mergedImage()
	f, err := ReadFirmware(file)
	if err != nil {
		t.Fatal(err)
	}
	p, last := newROMPort(), 0
	if err := f.install(p, p.lines, func(percent int) { last = percent }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.flash[applicationAt:applicationAt+len(app)], app) || p.flash[bootloaderAt] != flashMagic ||
		p.flash[partitionsAt] != 0xAA || p.flash[bootSelectAt] != 1 {
		t.Fatal("the flash does not hold the image")
	}
	if !bytes.Equal(p.flash[partitionsEnd:bootSelectAt], bytes.Repeat([]byte{0x5A}, bootSelectAt-partitionsEnd)) {
		t.Fatal("the installation erased the settings")
	}
	if last != 100 || p.boots != 1 || p.loader || p.dtr || p.rts || p.lastBaud != romFastBaud {
		t.Fatalf("progress %d, boots %d, loader %v, DTR %v, RTS %v, baud %d", last, p.boots, p.loader, p.dtr, p.rts, p.lastBaud)
	}
}

func TestInstallFailures(t *testing.T) {
	shortROMWaits(t)
	file, _ := mergedImage()
	f, _ := ReadFirmware(file)
	for want, p := range map[string]*romPort{
		"not an ESP32":     func() *romPort { p := newROMPort(); p.chip = 9; return p }(),
		"what was written": func() *romPort { p := newROMPort(); p.damage = true; return p }(),
	} {
		if err := f.install(p, p.lines, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
		if p.boots != 1 {
			t.Errorf("%s: the board stays in the loader", want)
		}
	}
	if err := f.install(&linkPort{}, func(bool, bool) error { return nil }, nil); err == nil || !strings.Contains(err.Error(), "no ESP32 answers") {
		t.Errorf("a silent port: %v", err)
	}
}

// A SLIP end in the boot noise does not cost the reply after it.
func TestFrameAfterNoise(t *testing.T) {
	l := &romLoader{port: &linkPort{}, in: []byte("ets\xc0rst\xc0\x01\x08\xc0\xc0\x01\x0a\xc0")}
	for _, want := range []string{"rst", "\x01\x08", "\x01\x0a"} {
		if got, err := l.frame(time.Now()); err != nil || string(got) != want {
			t.Fatalf("frame = %q, %v, want %q", got, err, want)
		}
	}
}
