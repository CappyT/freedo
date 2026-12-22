package daemon

// bridge_link: moves the radio from the serial port to the Wi-Fi link of the bridge. Under the
// Home Assistant Supervisor the daemon writes the address and the key of the link into the
// options of its own add-on and restarts the add-on. The Supervisor lets an add-on do that for
// itself with SUPERVISOR_TOKEN. Elsewhere the user sets both by hand.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"freedo/cc1101"
)

// supervisorURL is the API of the Supervisor. Tests replace it.
var supervisorURL = "http://supervisor"

// The waits for the bridge on the network. Tests shorten them.
var (
	wifiJoinWait  = 40 * time.Second
	wifiJoinEvery = time.Second
	// wifiReachWait covers the 5 s for which a bridge keeps its USB host.
	wifiReachWait = 25 * time.Second
)

const supervisorTimeout = 20 * time.Second

// checkWiFi opens the Wi-Fi link of a bridge once. Tests replace it.
var checkWiFi = cc1101.CheckWiFi

// canLink reports whether this process can change its own add-on options.
func canLink() bool { return os.Getenv(supervisorTokenEnv) != "" }

func supervisorCall(ctx context.Context, method, path string, body, data any) error {
	ctx, cancel := context.WithTimeout(ctx, supervisorTimeout)
	defer cancel()
	var raw io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		raw = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, supervisorURL+path, raw)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv(supervisorTokenEnv))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		Result  string          `json:"result"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer)
	if resp.StatusCode != http.StatusOK || answer.Result != "ok" {
		return fmt.Errorf("the Supervisor refused %s: %s %s", path, resp.Status, answer.Message)
	}
	if err != nil {
		return err
	}
	if data != nil {
		return json.Unmarshal(answer.Data, data)
	}
	return nil
}

// storeBridgeLink puts the link into the options of the add-on in place of the serial port. The
// Supervisor does not start an add-on whose options name a port with no device, and the user
// unplugs the board after this. The other options stay.
func storeBridgeLink(ctx context.Context, address string, key []byte) error {
	// These are the options as the user wrote them. /addons/self/options/config has the value of
	// each !secret in its place, and a write would store it as plain text.
	var info struct {
		Options map[string]any `json:"options"`
	}
	if err := supervisorCall(ctx, http.MethodGet, "/addons/self/info", nil, &info); err != nil {
		return err
	}
	options := info.Options
	if options == nil {
		return errors.New("the Supervisor does not tell the options of the add-on")
	}
	delete(options, "serial_port")
	options["bridge_address"], options["bridge_key"] = address, hex.EncodeToString(key)
	return supervisorCall(ctx, http.MethodPost, "/addons/self/options", map[string]any{"options": options}, nil)
}

// restartAddon ends this process when it works.
func restartAddon() error {
	err := supervisorCall(context.Background(), http.MethodPost, "/addons/self/restart", nil, nil)
	if err != nil {
		log.Printf("bridge: the add-on does not restart: %v", err)
	}
	return err
}

// reachWiFi waits until the bridge answers on its Wi-Fi link with the key.
func reachWiFi(ctx context.Context, address string, key []byte) error {
	end := time.Now().Add(wifiReachWait)
	for {
		err := checkWiFi(address, key)
		if err == nil || !time.Now().Before(end) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wifiJoinEvery):
		}
	}
}

// bridgeWiFi is the network that a bridge gets with its firmware.
type bridgeWiFi struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
}

func (n bridgeWiFi) check() error {
	if len(n.SSID) == 0 || len(n.SSID) > 32 {
		return badf("wifi.ssid must have 1 to 32 bytes")
	}
	if len(n.Password) > 64 || len(n.Password) > 0 && len(n.Password) < 8 {
		return badf("wifi.password must have 8 to 64 bytes, or none for an open network")
	}
	return nil
}

// wifiBridge is the part of the bridge on USB that takes the network.
type wifiBridge interface {
	StoreWiFi(ssid, pass string, key []byte) error
	ClearWiFi() error
	WiFi() (cc1101.WiFiStatus, error)
}

// joinWiFi gives the bridge on USB its network and a new key, and waits for its address.
func joinWiFi(ctx context.Context, br wifiBridge, network bridgeWiFi) (address string, key []byte, err error) {
	key = make([]byte, cc1101.BridgeKeyLen)
	rand.Read(key)
	if err := br.StoreWiFi(network.SSID, network.Password, key); err != nil {
		return "", nil, err
	}
	for end := time.Now().Add(wifiJoinWait); time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(wifiJoinEvery):
		}
		if st, err := br.WiFi(); err == nil && st.Connected && !st.IP.IsUnspecified() {
			return st.IP.String(), key, nil
		}
	}
	_ = br.ClearWiFi()
	return "", nil, errors.New("the firmware is installed, but the bridge did not join the Wi-Fi network: check the name, the password and that it is a 2.4 GHz network. The bridge stays on USB")
}

// postBridgeLink moves the radio to the Wi-Fi link of a bridge that the browser set up.
func (d *daemon) postBridgeLink(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Address string `json:"address"`
		Key     string `json:"key"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if !canLink() {
		writeErr(w, http.StatusConflict, "only the Home Assistant add-on can change its own link: set the address and the key by hand")
		return
	}
	key, err := cc1101.ParseBridgeKey(b.Key)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "key: "+err.Error())
		return
	}
	address := strings.TrimSpace(b.Address)
	if ip := net.ParseIP(address); ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		writeErr(w, http.StatusBadRequest, "address must be the IP address of the bridge")
		return
	}
	// The restart of the add-on must not stop a firmware write.
	if !d.bridgeFW.claim(&d.bridgeFW.linking) {
		writeErr(w, http.StatusConflict, errBridgeBusy.Error())
		return
	}
	moved := false
	defer func() {
		if !moved {
			d.bridgeFW.release(&d.bridgeFW.linking)
		}
	}()
	if err := reachWiFi(r.Context(), address, key); err != nil {
		writeErr(w, http.StatusBadGateway, "freedo does not reach the bridge: "+err.Error())
		return
	}
	if err := storeBridgeLink(r.Context(), address, key); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	log.Printf("bridge: the radio moves to the Wi-Fi link at %s", address)
	writeJSON(w, http.StatusAccepted, map[string]any{"address": address, "restart": true})
	moved = true
	go func() {
		time.Sleep(500 * time.Millisecond) // the answer leaves first
		if restartAddon() != nil {
			// The options name the new link already, so the page tells the user to restart.
			f := &d.bridgeFW
			f.mu.Lock()
			defer f.mu.Unlock()
			f.linking, f.result = false, movedNoRestart
		}
	}()
}

// getBridgeImage serves the firmware image to the browser that flashes a board. The query chip
// names the chip that the browser found, esp32 when it is not there.
func (d *daemon) getBridgeImage(w http.ResponseWriter, r *http.Request) {
	chip := cmp.Or(r.URL.Query().Get("chip"), cc1101.ChipESP32)
	if f := d.bridgeFW.imageFor(chip); f != nil && f.CanInstall() {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(f.Image())
		return
	}
	writeErr(w, http.StatusNotFound, "this freedo comes with no bridge firmware for an empty board with this chip")
}
