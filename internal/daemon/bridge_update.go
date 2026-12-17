package daemon

// bridge_update: writes the bridge firmware that comes with the daemon to the bridge, over
// the link that the radio uses. The radio owns that link, so the request restarts the daemon.
// The new start leaves the radio off, updates the bridge while the API answers, and restarts
// once more to start the radio. The environment carries the request and the result over the
// two restarts, so neither survives the end of the process.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"freedo/cc1101"
)

const (
	bridgeUpdateEnv = "FREEDO_BRIDGE_UPDATE"
	bridgeUpdateRun = "run"
	bridgeUpdateOK  = "ok"
	// bridgeReachWait is how long the update tries to open the bridge.
	bridgeReachWait = 60 * time.Second
)

// bridgeReachEvery is the wait between two tries to open the bridge. Tests shorten it.
var bridgeReachEvery = 2 * time.Second

var errBridgeUpdating = errors.New("the firmware update of the bridge runs: the radio starts again after it")

// liveBanner is the banner of the bridge that the daemon opened last.
var liveBanner atomic.Pointer[string]

// flashBridge is the link of a bridge that takes an update.
type flashBridge interface {
	Banner() string
	Flash(image []byte, progress func(done int)) error
	Configure(...cc1101.ConfigureOption) error
	Close() error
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
	path    string
	banner  string // of the image, "" without a usable one
	running bool
	percent int
	result  string // of the last update since the start of the process: "", "ok" or the error
}

// takeBridgeUpdate reads and clears what the previous start left in the environment.
func takeBridgeUpdate() (run bool, result string) {
	v := os.Getenv(bridgeUpdateEnv)
	os.Unsetenv(bridgeUpdateEnv)
	if v == bridgeUpdateRun {
		return true, ""
	}
	return false, v
}

func (f *bridgeFirmware) init(path, result string) {
	f.path, f.result = path, result
	if path == "" {
		return
	}
	image, err := os.ReadFile(path)
	if err == nil {
		f.banner, err = cc1101.ImageBanner(image)
	}
	if err != nil {
		f.banner = ""
		log.Printf("WARNING: --bridge-firmware %s: %v: no update of the bridge", path, err)
	}
}

// bannerBuild is the build in the brackets of a banner.
func bannerBuild(banner string) string {
	_, rest, ok := strings.Cut(banner, "(")
	if !ok {
		return banner
	}
	return strings.TrimSuffix(rest, ")")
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
	view := map[string]any{"installed": nil, "available": nil, "update": false, "newer": false, "state": "idle"}
	if live := liveBanner.Load(); live != nil {
		view["installed"] = bannerBuild(*live)
		view["update"] = f.banner != "" && f.banner != *live && d.mode == "live"
		view["newer"] = newerBuild(bannerBuild(f.banner), bannerBuild(*live))
	}
	if f.banner != "" {
		view["available"] = bannerBuild(f.banner)
	}
	switch {
	case f.running:
		view["state"], view["percent"] = "running", f.percent
	case f.result == bridgeUpdateOK:
		view["state"] = "done"
	case f.result != "":
		view["state"], view["error"] = "failed", f.result
	}
	return view
}

func (d *daemon) getBridgeFirmware(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, d.bridgeFirmwareView())
}

// postBridgeFirmware asks for the update. The daemon restarts right after the answer.
func (d *daemon) postBridgeFirmware(w http.ResponseWriter, _ *http.Request) {
	if d.bridgeFW.banner == "" {
		writeErr(w, http.StatusConflict, "this freedo comes with no bridge firmware")
		return
	}
	if d.mode != "live" {
		writeErr(w, http.StatusConflict, "the bridge takes an update only while the radio runs")
		return
	}
	if update, _ := d.bridgeFirmwareView()["update"].(bool); !update {
		writeErr(w, http.StatusConflict, "the bridge runs this firmware already")
		return
	}
	os.Setenv(bridgeUpdateEnv, bridgeUpdateRun)
	select {
	case d.bridgeFW.request <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": "running", "percent": 0})
}

// updateBridge runs the update and asks main to restart, whatever the result: the previous
// firmware still runs after a failed one.
func (d *daemon) updateBridge(ctx context.Context, port string) {
	f := &d.bridgeFW
	f.mu.Lock()
	f.running = true
	f.mu.Unlock()
	result := bridgeUpdateOK
	err := d.writeBridge(ctx, port)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("bridge: the firmware update failed: %v", err)
		result = err.Error()
	} else {
		log.Printf("bridge: %s is installed", f.banner)
	}
	os.Setenv(bridgeUpdateEnv, result)
	select {
	case d.radioReady <- struct{}{}:
	default:
	}
}

func (d *daemon) writeBridge(ctx context.Context, port string) error {
	f := &d.bridgeFW
	image, err := os.ReadFile(f.path)
	if err != nil {
		return err
	}
	br, err := reachBridge(ctx, port)
	if err != nil {
		return err
	}
	defer br.Close()
	log.Printf("bridge: writing %s over %s", f.banner, br.Banner())
	err = br.Flash(image, func(done int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.percent = done * 100 / len(image)
	})
	if err != nil {
		return err
	}
	// The bridge keeps a new firmware only after this, and runs the previous one again otherwise.
	if err := br.Configure(); err != nil {
		return fmt.Errorf("the radio does not start with the new firmware, so the bridge goes back to the previous one: %w", err)
	}
	return nil
}

// reachBridge tries to open the bridge for bridgeReachWait.
func reachBridge(ctx context.Context, port string) (flashBridge, error) {
	end := time.Now().Add(bridgeReachWait)
	for {
		br, err := openFlashBridge(port)
		if err == nil || !time.Now().Before(end) {
			return br, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(bridgeReachEvery):
		}
	}
}
