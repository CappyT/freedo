package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"freedo/cc1101"
)

const testNewBanner = "CC1101BRIDGE v2.11 (9.9.9)"

type fakeFlashBridge struct {
	banner *string
	err    error
}

func (b fakeFlashBridge) Banner() string { return *b.banner }
func (b fakeFlashBridge) Close() error   { return nil }
func (b fakeFlashBridge) Configure(...cc1101.ConfigureOption) error {
	if bannerBuild(*b.banner) != bannerBuild(testNewBanner) {
		return errors.New("configured before the update")
	}
	return nil
}
func (b fakeFlashBridge) Flash(image []byte, progress func(int)) error {
	if b.err != nil {
		return b.err
	}
	progress(len(image))
	banner, err := cc1101.ImageBanner(image)
	if err != nil {
		return err
	}
	*b.banner = banner
	return nil
}

func (b fakeFlashBridge) StoreWiFi(string, string, []byte) error { return nil }
func (b fakeFlashBridge) ClearWiFi() error                       { return nil }
func (b fakeFlashBridge) WiFi() (cc1101.WiFiStatus, error) {
	return cc1101.WiFiStatus{Connected: true, IP: net.IPv4(192, 0, 2, 10)}, nil
}

func updateDaemon(t *testing.T, live string, flashErr error) *daemon {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bridge.bin")
	if err := os.WriteFile(path, append(append([]byte{0xE9}, make([]byte, 23)...), testNewBanner+"\x00...."...), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(bridgeUpdateEnv, "")
	running := live
	open, every, before := openFlashBridge, bridgeReachEvery, liveBanner.Load()
	openFlashBridge = func(string) (flashBridge, error) { return fakeFlashBridge{&running, flashErr}, nil }
	bridgeReachEvery = time.Millisecond
	liveBanner.Store(&live)
	t.Cleanup(func() { openFlashBridge, bridgeReachEvery = open, every; liveBanner.Store(before) })
	d := &daemon{mode: "live", radioReady: make(chan struct{}, 1), bridgeFW: bridgeFirmware{request: make(chan struct{}, 1)}}
	d.bridgeFW.init(path, "/dev/ttyTEST", "")
	return d
}

func postUpdate(d *daemon) int {
	w := httptest.NewRecorder()
	d.postBridgeFirmware(w, httptest.NewRequest(http.MethodPost, "/api/bridge/firmware", nil))
	return w.Code
}

func TestBridgeUpdate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		state string
	}{
		{"works", nil, "done"},
		{"fails", errors.New("the link broke"), "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", tc.err)
			if v := d.bridgeFirmwareView(); v["update"] != true || v["installed"] != "dev" || v["available"] != "9.9.9" {
				t.Fatalf("view = %v", v)
			}
			if code := postUpdate(d); code != http.StatusAccepted {
				t.Fatalf("status = %d", code)
			}
			<-d.bridgeFW.request
			// The next start runs the update, and the start after it shows the result once.
			if run, _, _ := takeBridgeUpdate(); !run {
				t.Fatal("the restart does not run the update")
			}
			d.updateBridge(context.Background(), "port")
			<-d.radioReady
			run, _, result := takeBridgeUpdate()
			if run {
				t.Fatal("the update runs again")
			}
			next := &daemon{mode: "live"}
			next.bridgeFW.init("", "", result)
			if v := next.bridgeFirmwareView(); v["state"] != tc.state {
				t.Fatalf("view after the update = %v", v)
			}
		})
	}
}

func TestBridgeUpdateRefusals(t *testing.T) {
	if code := postUpdate(updateDaemon(t, testNewBanner, nil)); code != http.StatusConflict {
		t.Errorf("the same firmware: %d", code)
	}
	d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", nil)
	d.mode = "mock"
	if code := postUpdate(d); code != http.StatusConflict {
		t.Errorf("no live radio: %d", code)
	}
	d = updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", nil)
	d.bridgeFW.images = nil
	if code := postUpdate(d); code != http.StatusConflict {
		t.Errorf("no image: %d", code)
	}
}

func TestBridgeFirmwareIgnoresAnotherFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600)
	var f bridgeFirmware
	f.init(path, "", "")
	if len(f.images) != 0 {
		t.Fatalf("images = %+v", f.images)
	}
}

// mergedFirmware is a merged image with an application of one empty segment.
func mergedFirmware(t *testing.T) string {
	t.Helper()
	file := bytes.Repeat([]byte{0xFF}, 0x11000)
	app := make([]byte, 112)
	app[0], app[1], app[28] = 0xE9, 1, 64
	copy(app[32:], testNewBanner+"\x00")
	file[0x1000] = 0xE9
	copy(file[0x10000:], app)
	return writeImage(t, file)
}

// testS3Banner is the banner of mergedFirmwareS3.
const testS3Banner = "CC1101BRIDGE v2.11 (9.9.9) esp32s3"

// mergedFirmwareS3 is the merged image of an ESP32-S3, with its bootloader at 0.
func mergedFirmwareS3(t *testing.T) string {
	t.Helper()
	file := bytes.Repeat([]byte{0xFF}, 0x11000)
	boot := make([]byte, 64)
	boot[0], boot[1], boot[12], boot[28] = 0xE9, 1, 9, 16
	app := make([]byte, 112)
	app[0], app[1], app[12], app[28] = 0xE9, 1, 9, 64
	copy(app[32:], testS3Banner+"\x00")
	copy(file, boot)
	copy(file[0x10000:], app)
	return writeImage(t, file)
}

func writeImage(t *testing.T, file []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "merged.bin")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A board with no firmware of the bridge gets it over the serial port, and so does one whose
// firmware is too old for the update over the link.
func TestBridgeInstall(t *testing.T) {
	old := &cc1101.FirmwareError{Found: "v2.10", Banner: "CC1101BRIDGE v2.10 (0.3.1)"}
	for name, missing := range map[string]error{"empty board": cc1101.ErrSilent, "old firmware": old} {
		t.Run(name, func(t *testing.T) {
			d := updateDaemon(t, "", nil)
			liveBanner.Store(nil)
			install := installFirmware
			t.Cleanup(func() { installFirmware = install; needsFirmware.Store(false) })
			noteFirmware(missing)
			d.mode = "mock"
			d.bridgeFW.init(mergedFirmware(t), "/dev/ttyTEST", "")
			running := ""
			openFlashBridge = func(string) (flashBridge, error) {
				if running == "" {
					return nil, missing
				}
				return fakeFlashBridge{&running, nil}, nil
			}
			installFirmware = func(images []*cc1101.Firmware, port string, progress func(int)) (*cc1101.Firmware, error) {
				if port != "/dev/ttyTEST" {
					t.Errorf("port = %s", port)
				}
				progress(100)
				running = images[0].Banner
				return images[0], nil
			}
			v := d.bridgeFirmwareView()
			if v["install"] != true || v["update"] != false || v["available"] != "9.9.9" || v["port"] != "/dev/ttyTEST" {
				t.Fatalf("view = %v", v)
			}
			if want := map[string]any{"empty board": nil, "old firmware": "0.3.1"}[name]; v["installed"] != want {
				t.Fatalf("installed = %v, want %v", v["installed"], want)
			}
			if code := postUpdate(d); code != http.StatusAccepted {
				t.Fatalf("status = %d", code)
			}
			takeBridgeUpdate()
			d.updateBridge(context.Background(), "/dev/ttyTEST")
			if _, _, result := takeBridgeUpdate(); result != bridgeUpdateOK {
				t.Fatalf("result = %q", result)
			}
		})
	}
}

// No installation without the bootloader in the image, over the network, or while another
// fault keeps the radio off.
func TestBridgeInstallRefusals(t *testing.T) {
	t.Cleanup(func() { needsFirmware.Store(false) })
	for name, tc := range map[string]struct {
		merged bool
		port   string
		err    error
	}{
		"application image": {false, "/dev/ttyTEST", cc1101.ErrSilent},
		"Wi-Fi link":        {true, "tcp://192.0.2.10", cc1101.ErrSilent},
		"radio fault":       {true, "/dev/ttyTEST", cc1101.ErrNoSynthLock},
	} {
		d := updateDaemon(t, testNewBanner, nil)
		d.mode = "mock"
		if tc.merged {
			d.bridgeFW.init(mergedFirmware(t), tc.port, "")
		}
		d.bridgeFW.port = tc.port
		noteFirmware(tc.err)
		if code := postUpdate(d); code != http.StatusConflict {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// A firmware without the update over the link, or one whose radio does not start, gives way to
// the installation.
func TestBridgeInstallReplacesAnotherBuild(t *testing.T) {
	for _, mode := range []string{"live", "mock"} {
		d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", cc1101.ErrNoFlash)
		d.mode = mode
		d.bridgeFW.init(mergedFirmware(t), "/dev/ttyTEST", "")
		install, installed := installFirmware, false
		installFirmware = func(images []*cc1101.Firmware, _ string, _ func(int)) (*cc1101.Firmware, error) {
			installed = true
			openFlashBridge = func(string) (flashBridge, error) { return fakeFlashBridge{&images[0].Banner, nil}, nil }
			return images[0], nil
		}
		t.Cleanup(func() { installFirmware = install })
		if code := postUpdate(d); code != http.StatusAccepted {
			t.Fatalf("%s: status = %d", mode, code)
		}
		takeBridgeUpdate()
		if _, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); err != nil || !installed {
			t.Fatalf("%s: installed=%v err=%v", mode, installed, err)
		}
	}
}

// After the write over the link the bridge goes back to its previous firmware by itself, so no
// failure of the update may lead to the installation.
func TestFailedUpdateKeepsThePreviousFirmware(t *testing.T) {
	install := installFirmware
	t.Cleanup(func() { installFirmware = install })
	installFirmware = func([]*cc1101.Firmware, string, func(int)) (*cc1101.Firmware, error) {
		t.Error("the installation ran")
		return nil, nil
	}
	for name, failure := range map[string]error{
		"silent new image": fmt.Errorf("the bridge did not come back: %w", cc1101.ErrSilent),
		"too old for this": fmt.Errorf("the bridge did not come back: %w", &cc1101.FirmwareError{Found: "v2.10"}),
	} {
		d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", failure)
		d.bridgeFW.init(mergedFirmware(t), "/dev/ttyTEST", "")
		if _, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); !errors.Is(err, failure) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// deafBridge has a radio that does not start.
type deafBridge struct{ fakeFlashBridge }

func (deafBridge) Configure(...cc1101.ConfigureOption) error { return cc1101.ErrNoSynthLock }

// Only an update over the link has a firmware to go back to.
func TestRadioFaultAfterTheWrite(t *testing.T) {
	install := installFirmware
	t.Cleanup(func() { installFirmware = install })
	installFirmware = func(images []*cc1101.Firmware, _ string, _ func(int)) (*cc1101.Firmware, error) {
		return images[0], nil
	}
	for flash, back := range map[error]bool{nil: true, cc1101.ErrNoFlash: false} {
		d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", nil)
		d.bridgeFW.init(mergedFirmware(t), "/dev/ttyTEST", "")
		live := "CC1101BRIDGE v2.11 (dev)"
		openFlashBridge = func(string) (flashBridge, error) { return deafBridge{fakeFlashBridge{&live, flash}}, nil }
		_, err := d.writeBridge(context.Background(), "/dev/ttyTEST")
		if !errors.Is(err, cc1101.ErrNoSynthLock) || strings.Contains(err.Error(), "goes back") != back {
			t.Errorf("flash %v: %v", flash, err)
		}
	}
}

// A board that does not answer leaves the daemon up, so that the dashboard can install.
func TestSilentBoardKeepsTheDaemonUp(t *testing.T) {
	old := openBridge
	openBridge = func(string) (bridgeLink, error) { return nil, cc1101.ErrSilent }
	t.Cleanup(func() { openBridge = old; needsFirmware.Store(false) })
	_, mode, fault, retry, err := openRadio(nil, "/dev/ttyTEST", make([]byte, 8), 0, true, false, bridgeSettings{})
	if err != nil || mode != "mock" || fault == "" || !retry || !needsFirmware.Load() {
		t.Fatalf("mode=%s fault=%q retry=%v needs=%v err=%v", mode, fault, retry, needsFirmware.Load(), err)
	}
}

func TestNewerBuild(t *testing.T) {
	// Each build comes after the one before it.
	order := []string{"0.9.0", "0.12.0-beta.2", "0.12.0-beta.10", "0.12.0-wifi", "0.12.0-wifi.1", "0.12.0", "0.12.1-beta.4", "1.0.0"}
	for i, a := range order {
		for j, b := range order {
			if got := newerBuild(a, b); got != (i > j) {
				t.Errorf("newerBuild(%s, %s) = %v", a, b, got)
			}
		}
	}
	for _, pair := range [][2]string{{"dev", "0.12.0"}, {"0.12.0", "dev"}, {"0.12", "0.11.0"}} {
		if newerBuild(pair[0], pair[1]) {
			t.Errorf("newerBuild(%s, %s) = true", pair[0], pair[1])
		}
	}
}

// A bridge with a newer build than the image still takes the image, but not as an update.
func TestBridgeFirmwareOlderImage(t *testing.T) {
	for live, newer := range map[string]bool{"9.9.8": true, "10.0.0": false, "dev": false} {
		v := updateDaemon(t, "CC1101BRIDGE v2.11 ("+live+")", nil).bridgeFirmwareView()
		if v["update"] != true || v["newer"] != newer {
			t.Errorf("%s: view = %v", live, v)
		}
	}
}
