package daemon

// bridge_update: writes the bridge firmware that comes with the daemon to the bridge, over
// the link that the radio uses. The radio owns that link, so the request restarts the daemon.
// The new start leaves the radio off, updates the bridge while the API answers, and restarts
// once more to start the radio. The environment carries the request and the result over the
// two restarts, so neither survives the end of the process.
//
// A board on a serial port that has no bridge firmware, or one that is too old, gets the whole
// firmware through the ROM loader of its chip. The radio does not run then, and the rest is the same.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"freedo/cc1101"
)

const (
	bridgeUpdateEnv = "FREEDO_BRIDGE_UPDATE"
	bridgeUpdateRun = "run"
	// bridgeWiFiEnv is the descriptor of a pipe with the network of the request, for the start
	// that runs it. The environment of a process stays readable, so it does not hold the password.
	bridgeWiFiEnv  = "FREEDO_BRIDGE_WIFI"
	bridgeUpdateOK = "ok"
	// bridgeReachWait is how long the update tries to open the bridge.
	bridgeReachWait = 60 * time.Second
)

// bridgeReachEvery is the wait between two tries to open the bridge. Tests shorten it.
var bridgeReachEvery = 2 * time.Second

var errBridgeUpdating = errors.New("the firmware update of the bridge runs: the radio starts again after it")

var errBridgeBusy = errors.New("an update of the bridge, its move to Wi-Fi or an import of the state runs already")

// movedNoRestart is the result of a move whose restart of the add-on failed.
const movedNoRestart = "the bridge is on the Wi-Fi network now: restart the add-on to use it there"

// liveBanner is the banner of the bridge that the daemon opened last.
var liveBanner atomic.Pointer[string]

// needsFirmware says that the last open found a board with no bridge firmware, or with one that
// this daemon cannot work with.
var needsFirmware atomic.Bool

func firmwareMissing(err error) bool {
	var old *cc1101.FirmwareError
	return errors.Is(err, cc1101.ErrSilent) || errors.As(err, &old)
}

// noteFirmware keeps what an open of the bridge says about its firmware.
func noteFirmware(err error) {
	needsFirmware.Store(firmwareMissing(err))
	var old *cc1101.FirmwareError
	if errors.As(err, &old) && old.Banner != "" {
		liveBanner.Store(&old.Banner)
	}
}

// installFirmware writes the image of the chip of the board on a serial port, one of images,
// and returns it. Tests replace it.
var installFirmware = func(images []*cc1101.Firmware, port string, progress func(percent int)) (*cc1101.Firmware, error) {
	return cc1101.Install(port, images, progress)
}

// flashBridge is the link of a bridge that takes an update.
type flashBridge interface {
	Banner() string
	Flash(image []byte, progress func(done int)) error
	Configure(...cc1101.ConfigureOption) error
	Close() error
	wifiBridge
}

// openFlashBridge opens the bridge for an update. Tests replace it.
var openFlashBridge = func(port string) (flashBridge, error) {
	br, err := cc1101.Open(port)
	if err != nil {
		return nil, err
	}
	return br, nil
}

// bridgeFirmware is the image of the daemon and the state of an update.
type bridgeFirmware struct {
	request chan struct{} // an update is asked for: restart to run it

	mu      sync.Mutex
	port    string
	images  []*cc1101.Firmware // one for each chip, none without a usable one
	network *bridgeWiFi        // the update also moves the bridge to this network
	running bool
	linking bool // postBridgeLink moves the add-on to a Wi-Fi link
	// importing is true while an import of the state runs, which ends in a restart like the others.
	importing bool
	moved     bool // the options name the Wi-Fi link now, so the whole add-on restarts
	percent   int
	result    string // of the last update since the start of the process: "", "ok" or the error
}

// takeBridgeUpdate reads and clears what the previous start left in the environment.
func takeBridgeUpdate() (run bool, network *bridgeWiFi, result string) {
	v, raw := os.Getenv(bridgeUpdateEnv), os.Getenv(bridgeWiFiEnv)
	os.Unsetenv(bridgeUpdateEnv)
	os.Unsetenv(bridgeWiFiEnv)
	if v != bridgeUpdateRun {
		return false, nil, v
	}
	if raw != "" {
		var err error
		if network, err = receiveNetwork(raw); err != nil {
			return false, nil, "the Wi-Fi network did not reach the update: " + err.Error()
		}
	}
	return true, network, ""
}

// handNetwork leaves the network in a pipe for the next start of the process.
func handNetwork(network *bridgeWiFi) error {
	raw, err := json.Marshal(network)
	if err != nil {
		return err
	}
	var fd [2]int
	if err := syscall.Pipe(fd[:]); err != nil {
		return err
	}
	_, err = syscall.Write(fd[1], raw) // the buffer of a pipe holds far more
	syscall.Close(fd[1])
	if err != nil {
		syscall.Close(fd[0])
		return err
	}
	return os.Setenv(bridgeWiFiEnv, strconv.Itoa(fd[0]))
}

// keepNetworkOnExec lets the pipe of handNetwork pass to the next start.
func keepNetworkOnExec() {
	if fd, err := strconv.Atoi(os.Getenv(bridgeWiFiEnv)); err == nil {
		_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0)
	}
}

func receiveNetwork(descriptor string) (*bridgeWiFi, error) {
	fd, err := strconv.Atoi(descriptor)
	if err != nil || fd <= 2 {
		return nil, errors.New("it is not there")
	}
	pipe := os.NewFile(uintptr(fd), "network")
	defer pipe.Close()
	network := new(bridgeWiFi)
	if err := json.NewDecoder(io.LimitReader(pipe, 4096)).Decode(network); err != nil {
		return nil, err
	}
	return network, nil
}

// claim sets one of the flags of f, unless an update, a move or an import runs. Each of them restarts the
// daemon and would cut the others.
func (f *bridgeFirmware) claim(flag *bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running || f.linking || f.importing {
		return false
	}
	*flag = true
	return true
}

func (f *bridgeFirmware) release(flag *bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*flag = false
}

// init reads the images of --bridge-firmware, a list separated by commas with one image for each
// chip.
func (f *bridgeFirmware) init(paths, port, result string) {
	f.port, f.result, f.images = port, result, nil
	if paths == "" {
		return
	}
	for _, path := range strings.Split(paths, ",") {
		file, err := os.ReadFile(path)
		var fw *cc1101.Firmware
		if err == nil {
			fw, err = cc1101.ReadFirmware(file)
		}
		if err == nil && f.imageFor(fw.Chip) != nil {
			err = fmt.Errorf("a second image for %s", fw.Chip)
		}
		if err != nil {
			log.Printf("WARNING: --bridge-firmware %s: %v: no update of the bridge from it", path, err)
			continue
		}
		f.images = append(f.images, fw)
	}
}

// imageFor is the image for a chip, nil without one.
func (f *bridgeFirmware) imageFor(chip string) *cc1101.Firmware {
	for _, fw := range f.images {
		if fw.Chip == chip {
			return fw
		}
	}
	return nil
}

// current is the image for the chip of the bridge that the daemon opened last, the one for the
// ESP32 before it opened one.
func (f *bridgeFirmware) current() *cc1101.Firmware {
	chip := cc1101.ChipESP32
	if live := liveBanner.Load(); live != nil {
		chip = cc1101.BannerChip(*live)
	}
	return f.imageFor(chip)
}

// installable reports whether one of the images can start an empty board.
func (f *bridgeFirmware) installable() bool {
	return slices.ContainsFunc(f.images, (*cc1101.Firmware).CanInstall)
}

// bannerBuild is the build in the brackets of a banner.
func bannerBuild(banner string) string {
	_, rest, ok := strings.Cut(banner, "(")
	if !ok {
		return banner
	}
	build, _, _ := strings.Cut(rest, ")")
	return build
}

var buildVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// newerBuild reports whether build a is a later release than build b, by the order of semantic
// versioning. A build with no version, such as dev, is neither newer nor older.
func newerBuild(a, b string) bool {
	x, y := buildVersion.FindStringSubmatch(a), buildVersion.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		if c := compareNumbers(x[i], y[i]); c != 0 {
			return c > 0
		}
	}
	if x[4] == "" || y[4] == "" {
		return x[4] == "" && y[4] != "" // a release comes after its pre-releases
	}
	return slices.CompareFunc(strings.Split(x[4], "."), strings.Split(y[4], "."), comparePreRelease) > 0
}

func isNumber(s string) bool { return strings.Trim(s, "0123456789") == "" }

// compareNumbers compares two numbers of any length.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

// comparePreRelease compares one part of a pre-release: a number comes before a word.
func comparePreRelease(a, b string) int {
	switch na, nb := isNumber(a), isNumber(b); {
	case na && nb:
		return compareNumbers(a, b)
	case na:
		return -1
	case nb:
		return 1
	}
	return strings.Compare(a, b)
}

func (d *daemon) bridgeFirmwareView() map[string]any {
	f := &d.bridgeFW
	f.mu.Lock()
	defer f.mu.Unlock()
	view := map[string]any{"installed": nil, "available": nil, "update": false, "newer": false, "install": false, "state": "idle", "port": nil,
		// The browser can flash a board at its own USB port, and freedo can move to its Wi-Fi link.
		"web_flash": f.installable(), "link": canLink()}
	if cc1101.SerialPort(f.port) {
		view["port"] = f.port
	}
	live := liveBanner.Load()
	if live != nil {
		view["installed"] = bannerBuild(*live)
	}
	if image := f.current(); image != nil {
		view["available"] = bannerBuild(image.Banner)
		view["update"] = live != nil && image.Banner != *live && d.mode == "live"
		view["newer"] = live != nil && newerBuild(bannerBuild(image.Banner), bannerBuild(*live))
	}
	if len(f.images) > 0 {
		// A bridge whose radio does not start can need another build, such as one that knows its radio
		// chip. The installation reads the chip of the board and takes its image.
		image := f.current()
		other := needsFirmware.Load() || live != nil && (image == nil || image.Banner != *live)
		view["install"] = d.mode != "live" && !f.running && other && f.canInstall()
	}
	switch {
	case f.running:
		view["state"], view["percent"] = "running", f.percent
	case f.result == bridgeUpdateOK:
		view["state"] = "done"
	case f.result != "":
		view["state"], view["error"], view["restart_addon"] = "failed", f.result, f.result == movedNoRestart
	}
	return view
}

// canInstall reports whether a board with no bridge firmware can get one here.
func (f *bridgeFirmware) canInstall() bool {
	return f.installable() && cc1101.SerialPort(f.port)
}

func (d *daemon) getBridgeFirmware(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, d.bridgeFirmwareView())
}

// postBridgeFirmware asks for the update or the installation, and with wifi for the move of a
// bridge on USB to the network. The daemon restarts right after the answer.
func (d *daemon) postBridgeFirmware(w http.ResponseWriter, r *http.Request) {
	var b struct {
		WiFi *bridgeWiFi `json:"wifi"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if len(d.bridgeFW.images) == 0 {
		writeErr(w, http.StatusConflict, "this freedo comes with no bridge firmware")
		return
	}
	view := d.bridgeFirmwareView()
	if view["state"] == "running" {
		writeErr(w, http.StatusConflict, errBridgeBusy.Error())
		return
	}
	if install, _ := view["install"].(bool); !install {
		if d.mode != "live" {
			writeErr(w, http.StatusConflict, "the bridge takes an update only while the radio runs, and an installation only on a serial port with a board that has no usable firmware")
			return
		}
		if update, _ := view["update"].(bool); !update && b.WiFi == nil {
			writeErr(w, http.StatusConflict, "the bridge runs this firmware already")
			return
		}
	}
	if b.WiFi != nil {
		if err := b.WiFi.check(); err != nil {
			writeInstallErr(w, err)
			return
		}
		if !canLink() || !cc1101.SerialPort(d.bridgeFW.port) {
			writeErr(w, http.StatusConflict, "only the Home Assistant add-on with the bridge on a serial port can move it to Wi-Fi")
			return
		}
	}
	// It runs until the restart too, so that a page does not take the old state for the end.
	if !d.bridgeFW.claim(&d.bridgeFW.running) {
		writeErr(w, http.StatusConflict, errBridgeBusy.Error())
		return
	}
	if b.WiFi != nil {
		if err := handNetwork(b.WiFi); err != nil {
			d.bridgeFW.release(&d.bridgeFW.running)
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	os.Setenv(bridgeUpdateEnv, bridgeUpdateRun)
	select {
	case d.bridgeFW.request <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": "running", "percent": 0})
}

// updateBridge runs the update and asks main to restart, whatever the result: the previous
// firmware still runs after a failed update, and a failed installation can run again.
func (d *daemon) updateBridge(ctx context.Context, port string) {
	f := &d.bridgeFW
	f.mu.Lock()
	f.running = true
	f.mu.Unlock()
	result := bridgeUpdateOK
	banner, err := d.writeBridge(ctx, port)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("bridge: the firmware update failed: %v", err)
		result = err.Error()
	} else {
		log.Printf("bridge: %s is installed", banner)
	}
	if f.moved {
		if err := restartAddon(); err == nil {
			return
		}
		result = movedNoRestart
	}
	os.Setenv(bridgeUpdateEnv, result)
	select {
	case d.radioReady <- struct{}{}:
	default:
	}
}

// writeBridge returns the banner of the firmware that the bridge runs at its end.
func (d *daemon) writeBridge(ctx context.Context, port string) (string, error) {
	f := &d.bridgeFW
	if len(f.images) == 0 {
		return "", errors.New("no usable firmware image")
	}
	progress := func(percent int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.percent = percent
	}
	br, err := reachBridge(ctx, port)
	// Only a board that takes no update over the link gets the installation: one with no usable
	// firmware, or with one that refuses the first request of an update. After a failed update the
	// bridge goes back to its previous firmware, and an installation would remove that one.
	install, onTrial := firmwareMissing(err), false
	if err == nil {
		image := f.imageFor(cc1101.BannerChip(br.Banner()))
		switch {
		case image == nil:
			br.Close()
			return "", fmt.Errorf("this freedo has no bridge firmware for the chip of %s", br.Banner())
		case f.network == nil || br.Banner() != image.Banner:
			log.Printf("bridge: writing %s over %s", image.Banner, br.Banner())
			err = br.Flash(image.App, func(done int) { progress(done * 100 / len(image.App)) })
			onTrial = err == nil
			if err != nil {
				br.Close()
				install = errors.Is(err, cc1101.ErrNoFlash)
			}
		}
	}
	if install && f.canInstall() {
		log.Printf("bridge: writing the bridge firmware to the board on %s through its ROM loader", port)
		image, ierr := installFirmware(f.images, port, progress)
		if ierr != nil {
			return "", ierr
		}
		log.Printf("bridge: the board took %s", image.Banner)
		br, err = reachBridge(ctx, port)
	}
	if err != nil {
		return "", err
	}
	open := true
	closeBridge := func() {
		if open {
			open = false
			br.Close()
		}
	}
	defer closeBridge()
	// The bridge keeps a new firmware only after this, and runs the previous one again otherwise.
	if err := br.Configure(); err != nil {
		if !onTrial {
			return "", fmt.Errorf("the radio does not start with the firmware on the bridge: %w", err)
		}
		return "", fmt.Errorf("the radio does not start with the new firmware, so the bridge goes back to the previous one: %w", err)
	}
	banner := br.Banner()
	if f.network == nil {
		return banner, nil
	}
	address, key, err := joinWiFi(ctx, br, *f.network)
	if err != nil {
		return "", err
	}
	closeBridge()
	if err := reachWiFi(ctx, address, key); err != nil {
		return "", fmt.Errorf("the bridge is on the Wi-Fi network at %s, but freedo does not reach it there, so the radio stays on USB: %w", address, err)
	}
	if err := storeBridgeLink(ctx, address, key); err != nil {
		return "", fmt.Errorf("the bridge is on the Wi-Fi network at %s, but the options of the add-on do not change: %w", address, err)
	}
	log.Printf("bridge: the radio moves to the Wi-Fi link at %s", address)
	f.moved = true
	return banner, nil
}

// reachBridge tries to open the bridge for bridgeReachWait. A board that answers with no usable
// firmware ends the wait.
func reachBridge(ctx context.Context, port string) (flashBridge, error) {
	end := time.Now().Add(bridgeReachWait)
	for {
		br, err := openFlashBridge(port)
		if err == nil || firmwareMissing(err) || !time.Now().Before(end) {
			return br, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(bridgeReachEvery):
		}
	}
}
