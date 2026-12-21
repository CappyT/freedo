package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeCloud answers as the tado cloud with synthetic values.
type fakeCloud struct {
	t       *testing.T
	token   func() (int, map[string]any)
	answers map[string]any // by path of the API; a number is the status of a refusal
	writes  int
	started chan struct{} // set: the next read of the API closes it and gets no answer
}

func newFakeCloud(t *testing.T) *fakeCloud {
	t.Helper()
	on := func(c float64) map[string]any {
		return map[string]any{"power": "ON", "temperature": map[string]any{"celsius": c, "fahrenheit": 0}}
	}
	week := "MONDAY_TO_SUNDAY"
	c := &fakeCloud{t: t, answers: map[string]any{
		"/me":      map[string]any{"email": "someone@example.org", "homes": []any{map[string]any{"id": 5, "name": "Home"}}},
		"/homes/5": map[string]any{"dateTimeZone": "Europe/Rome", "address": "synthetic"},
		"/homes/5/zones": []any{
			map[string]any{"id": 3, "name": "Lounge", "type": "HEATING",
				"openWindowDetection": map[string]any{"supported": true, "enabled": true, "timeoutInSeconds": 900},
				"devices":             []any{map[string]any{"serialNo": "VA9000000001"}}},
			map[string]any{"id": 4, "name": "Cooler", "type": "AIR_CONDITIONING"},
			map[string]any{"id": 0, "name": "Water", "type": "HOT_WATER"},
		},
		"/homes/5/zones/3/schedule/activeTimetable": map[string]any{"id": 1},
		"/homes/5/zones/3/schedule/timetables/1/blocks": []any{
			map[string]any{"dayType": week, "start": "00:00", "setting": on(18)},
			map[string]any{"dayType": week, "start": "22:00", "setting": map[string]any{"power": "OFF", "temperature": nil}},
		},
		"/homes/5/zones/3/earlyStart":                 map[string]any{"enabled": true},
		"/homes/5/zones/3/defaultOverlay":             map[string]any{"terminationCondition": map[string]any{"type": "TIMER", "durationInSeconds": 3600}},
		"/homes/5/zones/3/schedule/awayConfiguration": map[string]any{"autoAdjust": false, "setting": on(15)},
		"/homes/5/zones/0/schedule/activeTimetable":   map[string]any{"id": 0},
		"/homes/5/zones/0/schedule/timetables/0/blocks": []any{
			map[string]any{"dayType": week, "start": "00:00", "setting": map[string]any{"power": "ON", "temperature": nil}},
		},
	}}
	c.token = func() (int, map[string]any) { return 400, map[string]any{"error": "authorization_pending"} }
	srv := httptest.NewServer(c)
	auth, api := cloudAuthURL, cloudAPIURL
	cloudAuthURL, cloudAPIURL = srv.URL+"/oauth2", srv.URL+"/api"
	t.Cleanup(func() { srv.Close(); cloudAuthURL, cloudAPIURL = auth, api })
	return c
}

func (c *fakeCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch path, api := strings.CutPrefix(r.URL.Path, "/api"); {
	case api:
		if r.Method != http.MethodGet {
			c.writes++
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-token" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{})
			return
		}
		if c.started != nil {
			close(c.started)
			<-r.Context().Done()
			return
		}
		a, ok := c.answers[path]
		if !ok {
			a = http.StatusNotFound
		}
		if status, refused := a.(int); refused {
			writeJSON(w, status, map[string]any{"errors": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, a)
	case r.URL.Path == "/oauth2/device_authorize":
		writeJSON(w, http.StatusOK, map[string]any{"device_code": "synthetic-device", "user_code": "ABC123",
			"verification_uri_complete": "https://login.example/device?code=ABC123", "expires_in": 300, "interval": 5})
	case r.URL.Path == "/oauth2/token":
		if r.FormValue("device_code") != "synthetic-device" {
			c.t.Errorf("device code = %q", r.FormValue("device_code"))
		}
		status, body := c.token()
		writeJSON(w, status, body)
	}
}

// login brings the API to an open login.
func (c *fakeCloud) login(a *installAPI) {
	c.t.Helper()
	c.token = func() (int, map[string]any) {
		return 200, map[string]any{"access_token": "synthetic-token", "refresh_token": "synthetic-refresh", "expires_in": 599}
	}
	if code, out := a.call(http.MethodPost, "/api/install/import/login", nil); code != http.StatusCreated {
		c.t.Fatalf("login: %d %v", code, out)
	}
	a.d.cloudLogin.now.asked = time.Time{}
	if code, out := a.call(http.MethodGet, "/api/install/import/login", nil); code != http.StatusOK || out["state"] != "ready" {
		c.t.Fatalf("login: %d %v", code, out)
	}
}

func TestCloudLoginAndRead(t *testing.T) {
	a, c := newInstallAPI(t), newFakeCloud(t)
	if code, _ := a.call(http.MethodPost, "/api/install/import/read", map[string]any{"home": 5}); code != http.StatusConflict {
		t.Errorf("read without a login: %d", code)
	}
	code, out := a.call(http.MethodPost, "/api/install/import/login", nil)
	if code != http.StatusCreated || out["code"] != "ABC123" || out["url"] != "https://login.example/device?code=ABC123" || out["interval_sec"] != 5.0 {
		t.Fatalf("login: %d %v", code, out)
	}
	// The daemon keeps the pace that tado asks for, however often the page asks.
	asked := 0
	pending := c.token
	c.token = func() (int, map[string]any) { asked++; return pending() }
	for _, at := range []time.Time{time.Now(), {}} {
		a.d.cloudLogin.now.asked = at
		if _, out := a.call(http.MethodGet, "/api/install/import/login", nil); out["state"] != "pending" {
			t.Fatalf("state = %v", out)
		}
	}
	if asked != 1 {
		t.Errorf("%d questions, want 1", asked)
	}

	c.login(a)
	_, out = a.call(http.MethodGet, "/api/install/import/login", nil)
	if want := []any{map[string]any{"id": 5.0, "name": "Home"}}; !reflect.DeepEqual(out["homes"], want) {
		t.Errorf("homes = %v", out["homes"])
	}
	if code, _ := a.call(http.MethodPost, "/api/install/import/read", map[string]any{"home": 6}); code != http.StatusBadRequest {
		t.Errorf("another home: %d", code)
	}
	code, snapshot := a.call(http.MethodPost, "/api/install/import/read", map[string]any{"home": 5})
	if code != http.StatusOK {
		t.Fatalf("read: %d %v", code, snapshot)
	}
	raw, _ := json.Marshal(snapshot)
	for _, private := range []string{"VA9000000001", "example.org", "synthetic"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("the snapshot holds %s: %s", private, raw)
		}
	}
	zones := snapshot["zones"].([]any)
	if len(zones) != 2 {
		t.Fatalf("zones = %v", zones)
	}
	want := map[string]any{
		"id": 3.0, "name": "Lounge", "type": "HEATING", "early_start": true, "away_temperature_c": 15.0,
		"open_window":        map[string]any{"enabled": true, "duration_sec": 900.0},
		"device_overlay_end": map[string]any{"type": "TIMER", "duration_sec": 3600.0},
		"blocks": []any{
			map[string]any{"day_type": "MONDAY_TO_SUNDAY", "start": "00:00", "temperature_c": 18.0},
			map[string]any{"day_type": "MONDAY_TO_SUNDAY", "start": "22:00", "temperature_c": nil},
		},
	}
	if !reflect.DeepEqual(zones[0], want) {
		t.Errorf("room = %v\nwant   %v", zones[0], want)
	}
	if water := zones[1].(map[string]any); len(water["blocks"].([]any)) != 0 {
		t.Errorf("hot water = %v, want no program", water)
	}
	if a.d.cloudLogin.now != nil {
		t.Error("the login outlives the read")
	}
	if c.writes != 0 {
		t.Errorf("%d writes to the cloud", c.writes)
	}

	// The import takes the snapshot as it is.
	if code, out := a.call(http.MethodPost, "/api/install/import", snapshot); code != http.StatusOK {
		t.Fatalf("import: %d %v", code, out)
	}
	if n := len(a.d.inst.Load().Zones); n != 2 {
		t.Errorf("%d zones", n)
	}
}

func TestCloudLoginEnds(t *testing.T) {
	a, c := newInstallAPI(t), newFakeCloud(t)
	c.token = func() (int, map[string]any) { return 400, map[string]any{"error": "expired_token"} }
	a.call(http.MethodPost, "/api/install/import/login", nil)
	a.d.cloudLogin.now.asked = time.Time{}
	if _, out := a.call(http.MethodGet, "/api/install/import/login", nil); out["state"] != "expired" {
		t.Errorf("state = %v", out)
	}
	if _, out := a.call(http.MethodGet, "/api/install/import/login", nil); out["state"] != "none" {
		t.Errorf("state = %v", out)
	}

	c.login(a)
	a.call(http.MethodDelete, "/api/install/import/login", nil)
	if a.d.cloudLogin.now != nil {
		t.Error("the token stays after the end")
	}

	c.login(a)
	l := &a.d.cloudLogin
	l.mu.Lock()
	l.keep(l.now, time.Millisecond)
	l.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		l.mu.Lock()
		gone := l.now == nil
		l.mu.Unlock()
		if gone {
			return
		}
	}
	t.Error("the token outlives its time")
}

// A failed read ends the login like a complete one.
func TestCloudReadFails(t *testing.T) {
	for status, msg := range map[int]string{http.StatusTooManyRequests: "tomorrow", http.StatusInternalServerError: "HTTP 500"} {
		a, c := newInstallAPI(t), newFakeCloud(t)
		c.login(a)
		c.answers["/homes/5/zones/3/earlyStart"] = status
		code, out := a.call(http.MethodPost, "/api/install/import/read", map[string]any{"home": 5})
		if text, _ := out["error"].(string); code != http.StatusBadGateway || !strings.Contains(text, msg) {
			t.Errorf("%d: %d %v", status, code, out)
		}
		if a.d.cloudLogin.now != nil {
			t.Errorf("%d: the login outlives the read", status)
		}
	}
}

// The end of the login does not wait for a request to the cloud, and stops it.
func TestCloudLoginEndsDuringRead(t *testing.T) {
	a, c := newInstallAPI(t), newFakeCloud(t)
	c.login(a)
	c.started = make(chan struct{})
	read := make(chan int)
	go func() {
		code, _ := a.call(http.MethodPost, "/api/install/import/read", map[string]any{"home": 5})
		read <- code
	}()
	<-c.started
	// The cloud does not answer until its client goes away, so only the end of the login ends the read.
	if code, out := a.call(http.MethodDelete, "/api/install/import/login", nil); code != http.StatusOK {
		t.Errorf("delete: %d %v", code, out)
	}
	if code := <-read; code != http.StatusConflict {
		t.Errorf("read = %d, want 409", code)
	}
}
