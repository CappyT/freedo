package daemon

import (
	"encoding/json"
	"io"
	"testing"

	"freedo/internal/radio"
	"freedo/tado"
)

type linkCountRadio struct {
	*healthRadio
	links map[string]radio.LinkCount
}

func (r *linkCountRadio) LinkCounts() map[string]radio.LinkCount { return r.links }

// linkJSON is the link object of one device of health, as the route writes it.
func linkJSON(t *testing.T, health map[string]any, short string) string {
	t.Helper()
	devices, _ := health["devices"].([]map[string]any)
	for _, dev := range devices {
		if dev["short"] == short {
			raw, err := json.Marshal(dev["link"])
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
	}
	t.Fatalf("device %s is missing from health", short)
	return ""
}

// Health gives each device the link counts of the radio, and an empty link for
// a device with no transmission and for a radio that does not count.
func TestHealthReportsTheLinkOfEachDevice(t *testing.T) {
	if len(defaultInstall.Devices) < 2 {
		t.Fatal("the default installation needs two devices")
	}
	busy, idle := defaultInstall.Devices[0].Short(), defaultInstall.Devices[1].Short()
	emu := tado.NewEmu(defaultInstall.EmuConfig(), tado.NewUnhandledLogger(io.Discard))
	live := &linkCountRadio{healthRadio: &healthRadio{calRadio: newCalRadio(radio.Calibration{})}, links: map[string]radio.LinkCount{
		busy: {Tx: 42, Acked: 31},
	}}
	d := newDaemon(defaultInstall, emu, live, true, "live")
	health := d.healthEngine(emu, true)
	if got, want := linkJSON(t, health, busy), `{"tx":42,"txAcked":31,"weak":true,"windowSec":3600}`; got != want {
		t.Errorf("link of %s = %s, want %s", busy, got, want)
	}
	empty := `{"tx":0,"txAcked":0,"weak":false,"windowSec":3600}`
	if got := linkJSON(t, health, idle); got != empty {
		t.Errorf("link of %s, a device with no transmission = %s, want %s", idle, got, empty)
	}

	d = newDaemon(defaultInstall, emu, &healthRadio{calRadio: newCalRadio(radio.Calibration{})}, true, "live")
	if got := linkJSON(t, d.healthEngine(emu, true), busy); got != empty {
		t.Errorf("link with a radio that does not count = %s, want %s", got, empty)
	}
}

// A link is weak from 20 transmissions with under 80 % of them acknowledged.
func TestLinkIsWeakUnderEightyPercentFromTwentyTransmissions(t *testing.T) {
	for _, tc := range []struct {
		tx, acked int
		weak      bool
	}{
		{0, 0, false},
		{19, 0, false},
		{20, 0, true},
		{20, 15, true},
		{20, 16, false},
		{100, 79, true},
		{100, 80, false},
		{100, 100, false},
	} {
		got := linkView(radio.LinkCount{Tx: tc.tx, Acked: tc.acked})
		if got["weak"] != tc.weak || got["tx"] != tc.tx || got["txAcked"] != tc.acked || got["windowSec"] != 3600 {
			t.Errorf("%d transmissions, %d acknowledged: %v, want weak %t", tc.tx, tc.acked, got, tc.weak)
		}
	}
}

// The route writes the link object for every device, also on a radio with no
// counts.
func TestHealthRouteAlwaysHasTheLink(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	_, url := newAlertDaemon(t, in, clock)
	var h struct {
		Devices []struct {
			Device string `json:"device"`
			Link   *struct {
				WindowSec *int  `json:"windowSec"`
				Tx        *int  `json:"tx"`
				TxAcked   *int  `json:"txAcked"`
				Weak      *bool `json:"weak"`
			} `json:"link"`
		} `json:"devices"`
	}
	if code := getBounded(t, url+"/api/health", &h); code != 200 {
		t.Fatalf("GET /api/health: status %d", code)
	}
	if len(h.Devices) == 0 {
		t.Fatal("no devices in health")
	}
	for _, dev := range h.Devices {
		l := dev.Link
		if l == nil || l.WindowSec == nil || l.Tx == nil || l.TxAcked == nil || l.Weak == nil {
			t.Fatalf("%s: link = %+v, want the four fields", dev.Device, l)
		}
		if *l.WindowSec != 3600 || *l.Tx != 0 || *l.TxAcked != 0 || *l.Weak {
			t.Errorf("%s: link = %d s, %d, %d, %t, want 3600 s and no transmission", dev.Device, *l.WindowSec, *l.Tx, *l.TxAcked, *l.Weak)
		}
	}
}
