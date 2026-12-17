package cc1101

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func testImage() []byte {
	image := append([]byte{flashMagic}, bytes.Repeat([]byte{7}, 2500)...)
	return append(image, "CC1101BRIDGE v2.11 (1.2.3)\x00tail"...)
}

func TestFlash(t *testing.T) {
	flashRetryWait = 10 * time.Millisecond
	t.Cleanup(func() { flashRetryWait = tcpRedialEvery })
	f := newTCPFirmware(t, testBridgeKey())
	var got []byte
	var want [32]byte
	ended, swallow := false, true
	f.flash = func(p []byte) (byte, []byte) {
		count := func() []byte { return binary.BigEndian.AppendUint32(nil, uint32(len(got))) }
		switch p[0] {
		case flashBegin:
			got = nil
			copy(want[:], p[5:])
		case flashData:
			off := int(binary.BigEndian.Uint32(p[1:]))
			switch {
			case off+len(p)-5 == len(got): // a repeated block
			case off != len(got):
				return 0x14, count()
			default:
				got = append(got, p[5:]...)
				if swallow && off > 0 {
					swallow = false
					return 0, nil // no reply
				}
			}
		case flashEnd:
			ended = sha256.Sum256(got) == want
			build := "1.2.3"
			f.build.Store(&build)
		}
		return 0, count()
	}
	t.Setenv(BridgeKeyEnv, hex.EncodeToString(testBridgeKey()))
	b, err := Open(tcpScheme + f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	last := 0
	if err := b.Flash(testImage(), func(done int) { last = done }); err != nil {
		t.Fatal(err)
	}
	if b.Banner() != "CC1101BRIDGE v2.11 (1.2.3)" {
		t.Fatalf("banner = %q", b.Banner())
	}
	if !ended || !bytes.Equal(got, testImage()) || last != len(got) || swallow {
		t.Fatalf("ended=%v bytes=%d progress=%d lost reply used=%v", ended, len(got), last, !swallow)
	}

	f.flash = func([]byte) (byte, []byte) { return statusBadCmd, []byte{} }
	if err := b.Flash(testImage(), nil); !errors.Is(err, ErrNoFlash) {
		t.Fatalf("old firmware: %v", err)
	}
}

func TestImageBanner(t *testing.T) {
	if b, err := ImageBanner(testImage()); err != nil || b != "CC1101BRIDGE v2.11 (1.2.3)" {
		t.Fatalf("%q %v", b, err)
	}
	old := bytes.Replace(testImage(), []byte("v2.11"), []byte("v2.10"), 1)
	for name, image := range map[string][]byte{"empty": nil, "other": []byte("\xe9nothing"), "merged": testImage()[1:], "old": old} {
		if _, err := ImageBanner(image); err == nil {
			t.Errorf("%s image: no error", name)
		}
	}
}

// The sketch has no host harness, so this pins the trial of a new image.
func TestSketchFlashContract(t *testing.T) {
	ota, err := os.ReadFile("../firmware/cc1101_bridge/ota.h")
	if err != nil {
		t.Fatal(err)
	}
	ino, err := os.ReadFile("../firmware/cc1101_bridge/cc1101_bridge.ino")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`extern "C" bool verifyRollbackLater() { return true; }`,
		"OP_BEGIN = 1;", "OP_DATA = 2;", "OP_END = 3;",
		"esp_ota_mark_app_invalid_rollback_and_reboot()",
	} {
		if !strings.Contains(string(ota), want) {
			t.Errorf("ota.h does not say %q", want)
		}
	}
	for _, want := range []string{"CMD_FLASH = 0x14", "configured = true;\n      ota::accept();"} {
		if !strings.Contains(string(ino), want) {
			t.Errorf("the sketch does not say %q", want)
		}
	}
}
