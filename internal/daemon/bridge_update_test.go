package daemon

import (
	"context"
	"errors"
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
	if *b.banner != testNewBanner {
		return errors.New("configured before the update")
	}
	return nil
}
func (b fakeFlashBridge) Flash(image []byte, progress func(int)) error {
	if b.err != nil {
		return b.err
	}
	progress(len(image))
	*b.banner = testNewBanner
	return nil
}

func updateDaemon(t *testing.T, live string, flashErr error) *daemon {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bridge.bin")
	if err := os.WriteFile(path, []byte("\xe9....."+testNewBanner+"\x00...."), 0o600); err != nil {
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
	d.bridgeFW.init(path, "")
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
			if run, _ := takeBridgeUpdate(); !run {
				t.Fatal("the restart does not run the update")
			}
			d.updateBridge(context.Background(), "port")
			<-d.radioReady
			run, result := takeBridgeUpdate()
			if run {
				t.Fatal("the update runs again")
			}
			next := &daemon{mode: "live"}
			next.bridgeFW.init(d.bridgeFW.path, result)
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
	d.bridgeFW.banner = ""
	if code := postUpdate(d); code != http.StatusConflict {
		t.Errorf("no image: %d", code)
	}
}

func TestBridgeFirmwareIgnoresAnotherFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600)
	var f bridgeFirmware
	f.init(path, "")
	if f.banner != "" {
		t.Fatalf("banner = %q", f.banner)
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
