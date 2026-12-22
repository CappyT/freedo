package daemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"freedo/cc1101"
)

// fakeSupervisor holds the options of the add-on as the user wrote them and counts its restarts.
type fakeSupervisor struct {
	options   map[string]any
	restarted chan struct{}
	stuck     bool // the restart fails
}

func newFakeSupervisor(t *testing.T) *fakeSupervisor {
	t.Helper()
	s := &fakeSupervisor{options: map[string]any{"transmit": true, "serial_port": "/dev/ttyTEST", "api_token": "!secret freedo_token"}, restarted: make(chan struct{}, 4)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer supervisor-token" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"result": "error"})
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /addons/self/info":
			writeJSON(w, http.StatusOK, map[string]any{"result": "ok", "data": map[string]any{"slug": "freedo", "options": s.options}})
			return
		case "POST /addons/self/options":
			var b struct{ Options map[string]any }
			_ = json.NewDecoder(r.Body).Decode(&b)
			s.options = b.Options
		case "POST /addons/self/restart":
			if s.stuck {
				writeJSON(w, http.StatusBadRequest, map[string]any{"result": "error", "message": "no"})
				return
			}
			s.restarted <- struct{}{}
		default:
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": "ok", "data": map[string]any{}})
	}))
	url, check, every, join, reach := supervisorURL, checkWiFi, wifiJoinEvery, wifiJoinWait, wifiReachWait
	supervisorURL, wifiJoinEvery, wifiJoinWait, wifiReachWait = srv.URL, time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
	t.Setenv(supervisorTokenEnv, "supervisor-token")
	t.Setenv(bridgeWiFiEnv, "")
	t.Cleanup(func() {
		srv.Close()
		supervisorURL, checkWiFi, wifiJoinEvery, wifiJoinWait, wifiReachWait = url, check, every, join, reach
	})
	return s
}

func postBody(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return w
}

// The bridge on USB gets the network, and the add-on moves to the new link.
func TestBridgeMovesToWiFi(t *testing.T) {
	s := newFakeSupervisor(t)
	var key []byte
	checkWiFi = func(addr string, k []byte) error {
		if addr != "192.0.2.10" {
			t.Errorf("address = %s", addr)
		}
		key = k
		return nil
	}
	// The same firmware runs already: only the network changes.
	d := updateDaemon(t, testNewBanner, errors.New("no flash expected"))
	if w := postBody(d.postBridgeFirmware, `{"wifi":{"ssid":"home","password":"synthetic"}}`); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	for _, v := range os.Environ() {
		if strings.Contains(v, "synthetic") {
			t.Errorf("the environment holds the password: %s", v)
		}
	}
	run, network, _ := takeBridgeUpdate()
	if !run || network == nil || network.SSID != "home" || network.Password != "synthetic" {
		t.Fatalf("run=%v network=%+v", run, network)
	}
	if _, again, _ := takeBridgeUpdate(); again != nil {
		t.Fatal("the network stays in the environment")
	}
	d.bridgeFW.network = network
	d.updateBridge(context.Background(), "/dev/ttyTEST")
	<-s.restarted
	if s.options["bridge_address"] != "192.0.2.10" || s.options["bridge_key"] != hex.EncodeToString(key) || len(key) != cc1101.BridgeKeyLen {
		t.Errorf("options = %v", s.options)
	}
	if s.options["transmit"] != true || s.options["api_token"] != "!secret freedo_token" {
		t.Errorf("the other options changed: %v", s.options)
	}
	// The Supervisor does not start an add-on whose serial port is gone.
	if port, kept := s.options["serial_port"]; kept {
		t.Errorf("serial_port = %v after the move", port)
	}
}

// The network passes a real restart of the process, whose descriptors close otherwise.
func TestBridgeNetworkPassesTheRestart(t *testing.T) {
	const step = "FREEDO_TEST_RESTART"
	switch os.Getenv(step) {
	case "first":
		if err := handNetwork(&bridgeWiFi{SSID: "home", Password: "synthetic"}); err != nil {
			t.Fatal(err)
		}
		os.Setenv(bridgeUpdateEnv, bridgeUpdateRun)
		os.Setenv(step, "second")
		t.Fatal(reexec())
	case "second":
		run, network, result := takeBridgeUpdate()
		fmt.Printf("run=%v network=%v result=%q\n", run, *network, result)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBridgeNetworkPassesTheRestart$")
	cmd.Env = append(os.Environ(), step+"=first")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), `run=true network={home synthetic} result=""`) {
		t.Fatalf("%v: %s", err, out)
	}
}

// Nothing restarts the add-on during a firmware write, and no update starts during a move.
func TestBridgeLinkAndUpdateExclude(t *testing.T) {
	s := newFakeSupervisor(t)
	link := `{"address":"192.0.2.10","key":"` + strings.Repeat("ab", cc1101.BridgeKeyLen) + `"}`
	d := updateDaemon(t, "CC1101BRIDGE v2.11 (dev)", nil)
	checkWiFi = func(string, []byte) error {
		if code := postUpdate(d); code != http.StatusConflict {
			t.Errorf("an update during the move: %d", code)
		}
		if w := postBody(d.postBridgeLink, link); w.Code != http.StatusConflict {
			t.Errorf("a second move: %d", w.Code)
		}
		return errors.New("no route")
	}
	if w := postBody(d.postBridgeLink, link); w.Code != http.StatusBadGateway {
		t.Errorf("no route: %d", w.Code)
	}
	if code := postUpdate(d); code != http.StatusAccepted {
		t.Errorf("an update after a failed move: %d", code)
	}
	if w := postBody(d.postBridgeLink, link); w.Code != http.StatusConflict {
		t.Errorf("a move during the update: %d", w.Code)
	}
	if s.options["bridge_address"] != nil || len(s.restarted) != 0 {
		t.Errorf("options = %v, %d restarts", s.options, len(s.restarted))
	}
}

// offlineBridge never joins the network.
type offlineBridge struct {
	fakeFlashBridge
	cleared *bool
}

func (b offlineBridge) ClearWiFi() error                 { *b.cleared = true; return nil }
func (b offlineBridge) WiFi() (cc1101.WiFiStatus, error) { return cc1101.WiFiStatus{Stored: true}, nil }

func TestBridgeStaysOnUSB(t *testing.T) {
	s := newFakeSupervisor(t)
	d := updateDaemon(t, testNewBanner, nil)
	d.bridgeFW.network = &bridgeWiFi{SSID: "home", Password: "synthetic"}
	live, cleared := testNewBanner, false
	openFlashBridge = func(string) (flashBridge, error) { return offlineBridge{fakeFlashBridge{&live, nil}, &cleared}, nil }
	if _, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); err == nil || !cleared {
		t.Errorf("no network: err=%v cleared=%v", err, cleared)
	}
	openFlashBridge = func(string) (flashBridge, error) { return fakeFlashBridge{&live, nil}, nil }
	checkWiFi = func(string, []byte) error { return errors.New("no route") }
	if _, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); err == nil || !strings.Contains(err.Error(), "no route") {
		t.Errorf("no route: %v", err)
	}
	if s.options["bridge_address"] != nil || d.bridgeFW.moved {
		t.Errorf("options = %v", s.options)
	}
}

func TestBridgeWiFiRefusals(t *testing.T) {
	newFakeSupervisor(t)
	const network = `{"wifi":{"ssid":"home","password":"synthetic"}}`
	for body, want := range map[string]int{
		`{"wifi":{"ssid":""}}`:                        http.StatusBadRequest,
		`{"wifi":{"ssid":"home","password":"short"}}`: http.StatusBadRequest,
		`{"wifi":{"ssid":"home"}}`:                    http.StatusAccepted,
	} {
		if w := postBody(updateDaemon(t, testNewBanner, nil).postBridgeFirmware, body); w.Code != want {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	d := updateDaemon(t, testNewBanner, nil)
	d.bridgeFW.port = "tcp://192.0.2.10"
	if w := postBody(d.postBridgeFirmware, network); w.Code != http.StatusConflict {
		t.Errorf("on the Wi-Fi link: %d", w.Code)
	}
	t.Setenv(supervisorTokenEnv, "")
	if w := postBody(updateDaemon(t, testNewBanner, nil).postBridgeFirmware, network); w.Code != http.StatusConflict {
		t.Errorf("outside the add-on: %d", w.Code)
	}
}

func TestBridgeLink(t *testing.T) {
	s := newFakeSupervisor(t)
	checkWiFi = func(string, []byte) error { return nil }
	d := updateDaemon(t, testNewBanner, nil)
	key := strings.Repeat("ab", cc1101.BridgeKeyLen)
	for body, want := range map[string]int{
		`{"address":"192.0.2.10","key":"ab"}`:         http.StatusBadRequest,
		`{"address":"bridge/x","key":"` + key + `"}`:  http.StatusBadRequest,
		`{"address":"127.0.0.1","key":"` + key + `"}`: http.StatusBadRequest,
	} {
		if w := postBody(d.postBridgeLink, body); w.Code != want {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	body := `{"address":"192.0.2.10","key":"` + key + `"}`
	checkWiFi = func(string, []byte) error { return errors.New("no route") }
	if w := postBody(d.postBridgeLink, body); w.Code != http.StatusBadGateway || s.options["bridge_key"] != nil {
		t.Errorf("no route: %d %v", w.Code, s.options)
	}
	checkWiFi = func(string, []byte) error { return nil }
	if w := postBody(d.postBridgeLink, body); w.Code != http.StatusAccepted || strings.Contains(w.Body.String(), key) {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	<-s.restarted
	if s.options["bridge_address"] != "192.0.2.10" || s.options["bridge_key"] != key || s.options["transmit"] != true {
		t.Errorf("options = %v", s.options)
	}
	t.Setenv(supervisorTokenEnv, "")
	if w := postBody(d.postBridgeLink, body); w.Code != http.StatusConflict {
		t.Errorf("outside the add-on: %d", w.Code)
	}
}

// The options name the new link when the restart fails, so the page has to tell it.
func TestBridgeLinkWithoutRestart(t *testing.T) {
	s := newFakeSupervisor(t)
	s.stuck = true
	checkWiFi = func(string, []byte) error { return nil }
	d := updateDaemon(t, testNewBanner, nil)
	link := `{"address":"192.0.2.10","key":"` + strings.Repeat("ab", cc1101.BridgeKeyLen) + `"}`
	if w := postBody(d.postBridgeLink, link); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	for end := time.Now().Add(5 * time.Second); d.bridgeFirmwareView()["restart_addon"] != true; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("view = %v", d.bridgeFirmwareView())
		}
	}
	if !d.bridgeFW.claim(&d.bridgeFW.linking) {
		t.Error("the failed restart blocks a new move")
	}
}

func TestBridgeImage(t *testing.T) {
	d := updateDaemon(t, testNewBanner, nil)
	get := httptest.NewRequest(http.MethodGet, "/api/bridge/firmware/image", nil)
	w := httptest.NewRecorder()
	d.getBridgeImage(w, get)
	if w.Code != http.StatusNotFound || d.bridgeFirmwareView()["web_flash"] != false {
		t.Errorf("application image: %d", w.Code)
	}
	d.bridgeFW.init(mergedFirmware(t), "", "")
	w = httptest.NewRecorder()
	d.getBridgeImage(w, get)
	if w.Code != http.StatusOK || w.Body.Len() != 0x10000+112 || !bytes.Contains(w.Body.Bytes(), []byte(testNewBanner)) {
		t.Errorf("merged image: %d, %d bytes", w.Code, w.Body.Len())
	}
	if d.bridgeFirmwareView()["web_flash"] != true {
		t.Error("the view offers no installation in the browser")
	}
	w = httptest.NewRecorder()
	d.getBridgeImage(w, httptest.NewRequest(http.MethodGet, "/api/bridge/firmware/image?chip=esp32s3", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("an ESP32-S3 with no image for it: %d", w.Code)
	}
	d.bridgeFW.init(mergedFirmware(t)+","+mergedFirmwareS3(t), "", "")
	for chip, banner := range map[string]string{"esp32s3": testS3Banner, "esp32": testNewBanner, "": testNewBanner} {
		w = httptest.NewRecorder()
		d.getBridgeImage(w, httptest.NewRequest(http.MethodGet, "/api/bridge/firmware/image?chip="+chip, nil))
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(banner+"\x00")) {
			t.Errorf("chip %q: %d", chip, w.Code)
		}
	}
}

// The update takes the image of the chip of the bridge, and the view shows it.
func TestBridgeUpdatePicksTheChip(t *testing.T) {
	d := updateDaemon(t, "CC1101BRIDGE v2.11 (1.0.0) esp32s3", nil)
	d.bridgeFW.init(mergedFirmware(t)+","+mergedFirmwareS3(t), "/dev/ttyTEST", "")
	liveBanner.Store(new("CC1101BRIDGE v2.11 (1.0.0) esp32s3"))
	if v := d.bridgeFirmwareView(); v["available"] != "9.9.9" || v["installed"] != "1.0.0" || v["update"] != true {
		t.Fatalf("view = %v", v)
	}
	if got, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); err != nil || got != testS3Banner {
		t.Fatalf("wrote %q: %v", got, err)
	}
	d.bridgeFW.init(mergedFirmware(t), "/dev/ttyTEST", "")
	live := "CC1101BRIDGE v2.11 (1.0.0) esp32s3"
	openFlashBridge = func(string) (flashBridge, error) { return fakeFlashBridge{&live, nil}, nil }
	if _, err := d.writeBridge(context.Background(), "/dev/ttyTEST"); err == nil || !strings.Contains(err.Error(), "no bridge firmware for the chip") {
		t.Fatalf("an ESP32-S3 with no image for it: %v", err)
	}
}
