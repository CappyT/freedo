package cc1101

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.bug.st/serial"
)

// The first firmware of a board goes over USB through the ROM loader of the ESP32, with the
// serial protocol of esptool. The loader is in the chip, so this works on an empty board, on a
// board with other software and after a broken update.
const (
	romFlashBegin = 0x02
	romFlashData  = 0x03
	romSync       = 0x08
	romReadReg    = 0x0A
	romSPIParams  = 0x0B
	romSPIAttach  = 0x0D
	romBaud       = 0x0F
	romFlashMD5   = 0x13

	romStartBaud = 115200
	romFastBaud  = 460800
	romBlock     = 0x400

	// The ROM holds a word at this address that names the chip, see chips.
	romChipReg  = 0x40001000
	romChipWord = 0x00F01D83 // an ESP32

	slipEnd, slipEsc, slipEscEnd, slipEscEsc = 0xC0, 0xDB, 0xDC, 0xDD
)

// The layout of the flash that the Arduino core writes. The settings of the bridge lie between
// the partition table and the boot selection, at 0x9000, and an installation leaves them alone.
// The bootloader of an ESP32-S3 starts at 0, see chips.
const (
	flashSize      = 4 << 20
	bootloaderAt   = 0x1000
	partitionsAt   = 0x8000
	partitionsEnd  = 0x9000
	bootSelectAt   = 0xE000
	applicationAt  = 0x10000
	imageHeaderLen = 24
)

// The waits of the ROM loader. Tests shorten them.
var (
	romReplyWait = 3 * time.Second
	romEraseWait = 30 * time.Second // FLASH_BEGIN erases the whole region before it answers
	romLinePause = 50 * time.Millisecond
	romBootWait  = 2 * time.Second
)

// The chips that the bridge firmware runs on.
const (
	ChipESP32   = "esp32"
	ChipESP32S3 = "esp32s3"
)

// chips names each chip by the word of its ROM and by the chip id of its image header. The ROM
// loader of an ESP32-S3 takes a fifth word in FLASH_BEGIN, the flag for an encrypted write.
type chipInfo struct {
	name      string
	romWord   uint32
	imageID   uint16
	bootAt    int
	encrypted bool
}

var chips = []chipInfo{
	{ChipESP32, romChipWord, 0x0000, bootloaderAt, false},
	{ChipESP32S3, 0x00000009, 0x0009, 0, true},
}

// chipLabel is the name of a chip in a message.
func chipLabel(name string) string {
	if name == ChipESP32S3 {
		return "an ESP32-S3"
	}
	return "an ESP32"
}

// BannerChip names the chip of a PING banner. A build for another chip than the ESP32 names it
// after the parenthesis.
func BannerChip(banner string) string {
	if _, rest, ok := strings.Cut(banner, ")"); ok {
		if c := strings.TrimSpace(rest); c != "" {
			return c
		}
	}
	return ChipESP32
}

// imageChip names the chip of an image by the chip id of its header.
func imageChip(image []byte) (string, error) {
	if len(image) >= imageHeaderLen {
		id := binary.LittleEndian.Uint16(image[12:])
		for _, c := range chips {
			if c.imageID == id {
				return c.name, nil
			}
		}
	}
	return "", errors.New("the bridge firmware image is for a chip that freedo does not know")
}

// ErrSilent means that the board on the port does not speak the bridge protocol.
var ErrSilent = errSilent

// ErrNoBootloader means that an image holds the application only.
var ErrNoBootloader = errors.New("the image has no bootloader: the first installation needs the merged image of the bridge firmware")

// Firmware is the bridge firmware of a file: the application image, or the merged image that
// also holds the bootloader and the partition table.
type Firmware struct {
	Banner string
	// Chip is the chip that the image runs on, ChipESP32 or ChipESP32S3.
	Chip string
	// App is the application, for the update over the link.
	App []byte

	boot  []romPart
	image []byte
}

// Image is the merged image up to the end of the application.
func (f *Firmware) Image() []byte { return f.image }

type romPart struct {
	at   uint32
	data []byte
}

// CanInstall reports whether the file holds all that an empty board needs.
func (f *Firmware) CanInstall() bool { return f.boot != nil }

// ReadFirmware takes an application image or a merged image apart.
func ReadFirmware(file []byte) (*Firmware, error) {
	f := &Firmware{App: file}
	if at, ok := mergedBoot(file); ok {
		n, err := imageLen(file[applicationAt:])
		if err != nil {
			return nil, err
		}
		f.App = file[applicationAt : applicationAt+n]
		f.image = file[:applicationAt+n]
		f.boot = []romPart{
			{uint32(at), file[at:partitionsAt]},
			{partitionsAt, file[partitionsAt:partitionsEnd]},
			{bootSelectAt, file[bootSelectAt:applicationAt]},
		}
	}
	var err error
	if f.Banner, err = ImageBanner(f.App); err != nil {
		return f, err
	}
	if f.Chip, err = imageChip(f.App); err != nil {
		return nil, err
	}
	if c := BannerChip(f.Banner); c != f.Chip {
		return nil, fmt.Errorf("the bridge firmware image is for %s, but its banner names %s", chipLabel(f.Chip), chipLabel(c))
	}
	return f, nil
}

// mergedBoot finds the bootloader of a merged image. On an ESP32 it starts at 0x1000, after
// empty flash. On an ESP32-S3 it starts at 0, where an application image starts too: a
// bootloader is the one that ends before the partition table.
func mergedBoot(file []byte) (int, bool) {
	if len(file) <= applicationAt || file[applicationAt] != flashMagic {
		return 0, false
	}
	for _, c := range chips {
		if file[c.bootAt] != flashMagic {
			continue
		}
		if c.bootAt != 0 && file[0] == flashMagic {
			continue
		}
		if c.bootAt != 0 {
			return c.bootAt, true
		}
		if n, err := imageLen(file); err != nil || n > partitionsAt {
			continue
		}
		if chip, err := imageChip(file); err == nil && chip == c.name {
			return 0, true
		}
	}
	return 0, false
}

// imageLen is the length of the application image at the start of b. The merged image fills
// the rest of the flash.
func imageLen(b []byte) (int, error) {
	bad := errors.New("the bridge firmware image is damaged")
	if len(b) < imageHeaderLen || b[0] != flashMagic {
		return 0, bad
	}
	n := imageHeaderLen
	for range b[1] {
		if n+8 > len(b) {
			return 0, bad
		}
		size := binary.LittleEndian.Uint32(b[n+4:])
		if size > flashSize {
			return 0, bad
		}
		n += 8 + int(size)
	}
	n = n/16*16 + 16 // the checksum is the last byte of a block of 16
	if b[23] == 1 {
		n += 32 // SHA-256
	}
	if n > len(b) {
		return 0, bad
	}
	return n, nil
}

// SerialPort reports whether the name is a serial port and not a network link.
func SerialPort(portName string) bool {
	return portName != "" && !strings.HasPrefix(portName, tcpScheme)
}

// Install writes the whole firmware to the ESP32 on a serial port, whatever runs on it, and
// starts it. It keeps the stored settings of the bridge. progress gets the percent written.
func (f *Firmware) Install(portName string, progress func(percent int)) error {
	if !f.CanInstall() {
		return ErrNoBootloader
	}
	_, err := Install(portName, []*Firmware{f}, progress)
	return err
}

// Install writes the image of the chip on a serial port, one of images, and returns it.
func Install(portName string, images []*Firmware, progress func(percent int)) (*Firmware, error) {
	if !SerialPort(portName) {
		return nil, errors.New("an installation needs the board on a serial port")
	}
	if !slices.ContainsFunc(images, (*Firmware).CanInstall) {
		return nil, ErrNoBootloader
	}
	// This one opens first: the serial library locks the port against another open.
	lines, err := openModemLines(portName)
	if err != nil {
		return nil, err
	}
	defer lines.Close()
	p, err := serial.Open(portName, &serial.Mode{BaudRate: romStartBaud})
	if err != nil {
		return nil, err
	}
	defer p.Close()
	return install(p, func(dtr, rts bool) error { return lines.Set(p, dtr, rts) }, images, progress)
}

// install works on an open port. lines sets DTR and RTS.
func (f *Firmware) install(p serial.Port, lines func(dtr, rts bool) error, progress func(percent int)) error {
	_, err := install(p, lines, []*Firmware{f}, progress)
	return err
}

func install(p serial.Port, lines func(dtr, rts bool) error, images []*Firmware, progress func(percent int)) (*Firmware, error) {
	l := &romLoader{port: p, lines: lines}
	if err := l.enter(); err != nil {
		return nil, err
	}
	// The board starts what it holds, also after a failure.
	defer func() {
		_ = hardReset(p)
		time.Sleep(romBootWait)
	}()
	word, err := l.readReg(romChipReg)
	if err != nil {
		return nil, fmt.Errorf("read the chip type: %w", err)
	}
	chip := slices.IndexFunc(chips, func(c chipInfo) bool { return c.romWord == word })
	if chip < 0 {
		return nil, errors.New("the chip on this port is not an ESP32 or an ESP32-S3: the bridge firmware does not run on it")
	}
	l.encrypted = chips[chip].encrypted
	i := slices.IndexFunc(images, func(f *Firmware) bool { return f.Chip == chips[chip].name && f.CanInstall() })
	if i < 0 {
		return nil, fmt.Errorf("the chip on this port is %s, and this freedo has no bridge firmware for it", chipLabel(chips[chip].name))
	}
	f := images[i]
	if err := l.setup(); err != nil {
		return nil, err
	}
	// The application goes last, and the boot parts before it are small.
	parts := append(append([]romPart{}, f.boot...), romPart{applicationAt, f.App})
	total, done := 0, 0
	for _, part := range parts {
		total += len(part.data)
	}
	for _, part := range parts {
		err := l.write(part, func(n int) {
			if progress != nil {
				progress((done + n) * 100 / total)
			}
		})
		if err != nil {
			return nil, fmt.Errorf("write the flash at 0x%x: %w", part.at, err)
		}
		done += len(part.data)
	}
	return f, nil
}

// romLoader speaks the protocol of the ROM loader: SLIP frames with a command and its reply.
type romLoader struct {
	encrypted bool // FLASH_BEGIN takes the flag for an encrypted write
	port      serial.Port
	lines     func(dtr, rts bool) error
	in        []byte
}

// enter starts the ROM loader: the chip reads IO0 low when EN rises. The auto-reset circuit
// drives EN from RTS and IO0 from DTR, and with both asserted it releases both. So the two lines
// change together, in the order of esptool: a gap between them can start the application instead.
func (l *romLoader) enter() error {
	if err := l.port.SetReadTimeout(50 * time.Millisecond); err != nil {
		return err
	}
	for try := range 4 {
		// A large capacitor on EN needs the longer wait of every second try.
		boot := romLinePause * time.Duration(1+10*(try%2))
		for _, step := range []struct {
			dtr, rts bool
			hold     time.Duration
		}{
			{false, false, 0}, {true, true, 0},
			{false, true, 2 * romLinePause}, // EN low
			{true, false, boot},             // IO0 low, EN high
			{false, false, 0},
		} {
			if err := l.lines(step.dtr, step.rts); err != nil {
				return fmt.Errorf("reset the board: %w", err)
			}
			time.Sleep(step.hold)
		}
		l.port.ResetInputBuffer()
		l.in = nil
		for range 5 {
			if l.sync() == nil {
				return nil
			}
		}
	}
	return errors.New("no ESP32 answers on this port: check the port, or hold the BOOT button of the board during the start of the installation")
}

func (l *romLoader) sync() error {
	_, _, err := l.command(romSync, append([]byte{7, 7, 0x12, 0x20}, bytes.Repeat([]byte{0x55}, 32)...), 0, romReplyWait/20)
	if err != nil {
		return err
	}
	// The loader answers a SYNC eight times.
	for l.reply(romSync, romReplyWait/30) == nil {
	}
	return nil
}

func (l *romLoader) setup() error {
	if _, _, err := l.command(romBaud, words(romFastBaud, 0), 0, romReplyWait); err != nil {
		return fmt.Errorf("change the baud rate: %w", err)
	}
	if err := l.port.SetMode(&serial.Mode{BaudRate: romFastBaud}); err != nil {
		return err
	}
	time.Sleep(romLinePause)
	l.port.ResetInputBuffer()
	l.in = nil
	if _, _, err := l.command(romSPIAttach, words(0, 0), 0, romReplyWait); err != nil {
		return fmt.Errorf("attach the flash: %w", err)
	}
	if _, _, err := l.command(romSPIParams, words(0, flashSize, 0x10000, 0x1000, 0x100, 0xFFFF), 0, romReplyWait); err != nil {
		return fmt.Errorf("set the flash size: %w", err)
	}
	return nil
}

func (l *romLoader) readReg(addr uint32) (uint32, error) {
	value, _, err := l.command(romReadReg, words(addr), 0, romReplyWait)
	return value, err
}

// write erases and writes one part and compares its MD5 in the flash.
func (l *romLoader) write(part romPart, progress func(done int)) error {
	size := uint32(len(part.data))
	blocks := (size + romBlock - 1) / romBlock
	begin := words(size, blocks, romBlock, part.at)
	if l.encrypted {
		begin = append(begin, words(0)...)
	}
	if _, _, err := l.command(romFlashBegin, begin, 0, romEraseWait); err != nil {
		return fmt.Errorf("erase: %w", err)
	}
	for seq := range blocks {
		block := bytes.Repeat([]byte{0xFF}, romBlock)
		n := copy(block, part.data[seq*romBlock:])
		sum := uint32(0xEF)
		for _, b := range block {
			sum ^= uint32(b)
		}
		if _, _, err := l.command(romFlashData, append(words(romBlock, seq, 0, 0), block...), sum, romReplyWait); err != nil {
			return err
		}
		progress(int(seq*romBlock) + n)
	}
	_, got, err := l.command(romFlashMD5, words(part.at, size, 0, 0), 0, romEraseWait)
	if err != nil {
		return fmt.Errorf("read the checksum: %w", err)
	}
	want := md5.Sum(part.data)
	if !strings.EqualFold(string(got), hex.EncodeToString(want[:])) {
		return errors.New("the flash does not hold what was written")
	}
	return nil
}

func words(v ...uint32) []byte {
	var b []byte
	for _, w := range v {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

// command sends one request and returns the value and the data of its reply.
func (l *romLoader) command(op byte, data []byte, sum uint32, wait time.Duration) (uint32, []byte, error) {
	req := []byte{0, op}
	req = binary.LittleEndian.AppendUint16(req, uint16(len(data)))
	req = binary.LittleEndian.AppendUint32(req, sum)
	req = append(req, data...)
	out := []byte{slipEnd}
	for _, b := range req {
		switch b {
		case slipEnd:
			out = append(out, slipEsc, slipEscEnd)
		case slipEsc:
			out = append(out, slipEsc, slipEscEsc)
		default:
			out = append(out, b)
		}
	}
	for out = append(out, slipEnd); len(out) > 0; {
		n, err := l.port.Write(out)
		if err != nil {
			return 0, nil, err
		}
		out = out[n:]
	}
	return l.answer(op, wait)
}

func (l *romLoader) reply(op byte, wait time.Duration) error {
	_, _, err := l.answer(op, wait)
	return err
}

// answer reads frames until the reply to op. The last 4 bytes of a reply are the status.
func (l *romLoader) answer(op byte, wait time.Duration) (uint32, []byte, error) {
	for deadline := time.Now().Add(wait); ; {
		f, err := l.frame(deadline)
		if err != nil {
			return 0, nil, err
		}
		if len(f) < 12 || f[0] != 1 || f[1] != op {
			continue // the boot log, or a reply that came late
		}
		status := f[len(f)-4:]
		if status[0] != 0 {
			return 0, nil, fmt.Errorf("the loader refused command 0x%02x: error 0x%02x", op, status[1])
		}
		return binary.LittleEndian.Uint32(f[4:]), f[8 : len(f)-4], nil
	}
}

// frame reads the bytes between two SLIP ends. The second one stays, because it can be the start
// of the next frame when the first one was noise.
func (l *romLoader) frame(deadline time.Time) ([]byte, error) {
	buf := make([]byte, 512)
	for {
		if start := bytes.IndexByte(l.in, slipEnd); start >= 0 {
			if n := bytes.IndexByte(l.in[start+1:], slipEnd); n >= 0 {
				raw := l.in[start+1 : start+1+n]
				if n == 0 { // the end of one frame and the start of the next
					l.in = l.in[start+1:]
					continue
				}
				l.in = l.in[start+1+n:]
				raw = bytes.ReplaceAll(raw, []byte{slipEsc, slipEscEnd}, []byte{slipEnd})
				return bytes.ReplaceAll(raw, []byte{slipEsc, slipEscEsc}, []byte{slipEsc}), nil
			}
		}
		if !time.Now().Before(deadline) {
			return nil, errors.New("the loader does not answer")
		}
		n, err := l.port.Read(buf)
		if err != nil {
			return nil, err
		}
		l.in = append(l.in, buf[:n]...)
	}
}
