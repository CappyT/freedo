package daemon

import (
	"encoding/json"
	"testing"
	"time"
)

// boilerTimesOf reads the two times of GET /api/boiler as the route writes them.
func boilerTimesOf(t *testing.T, url string) (reportAt, circuitDemandAt string) {
	t.Helper()
	var b map[string]json.RawMessage
	if code := getBounded(t, url+"/api/boiler", &b); code != 200 {
		t.Fatalf("GET /api/boiler: status %d", code)
	}
	for _, key := range []string{"ReportAt", "CircuitDemandAt"} {
		if _, has := b[key]; !has {
			t.Fatalf("GET /api/boiler has no %s", key)
		}
	}
	return string(b["ReportAt"]), string(b["CircuitDemandAt"])
}

// TestBoilerRouteGivesTheTimesOfItsData: a listen-only daemon stamps the last
// hvac/mon report and the last circuit demand it hears, and GET /api/boiler
// gives both in UTC to the second, null before a first report.
func TestBoilerRouteGivesTheTimesOfItsData(t *testing.T) {
	clock := newTestClock(windowStart)
	in := windowInstall(t, nil)
	d, url := newAlertDaemon(t, in, clock)
	if !d.dryRun {
		t.Fatal("the daemon of the test transmits, want listen-only")
	}
	if report, demand := boilerTimesOf(t, url); report != "null" || demand != "null" {
		t.Fatalf("times at the start = %s and %s, want null", report, demand)
	}
	stamp := func() string { return `"` + clock.now().UTC().Format(time.RFC3339) + `"` }

	monReport(t, d, in, 0x7801, 40)
	if report, demand := boilerTimesOf(t, url); report != stamp() || demand != "null" {
		t.Fatalf("after an hvac/mon report: %s and %s, want %s and null", report, demand, stamp())
	}
	first := stamp()

	clock.advance(10 * time.Minute)
	demandPut(t, d, in, 0x7802, "1", 60)
	if report, demand := boilerTimesOf(t, url); report != first || demand != stamp() {
		t.Fatalf("after a circuit demand: %s and %s, want %s and %s", report, demand, first, stamp())
	}

	// The same boiler value again moves ReportAt.
	clock.advance(10 * time.Minute)
	monReport(t, d, in, 0x7803, 40)
	if report, _ := boilerTimesOf(t, url); report != stamp() {
		t.Errorf("after an unchanged hvac/mon report: %s, want %s", report, stamp())
	}
}
