package daemon

// heat_demand_test: the wall thermostat of zone 3 loses its observe
// subscription. The coordinator owns zone 3, the thermostat observes it, and
// answers a notification under a dead token with an empty RST. Frames, values
// and clocks are synthetic.

import (
	"bytes"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"freedo/tado"
)

type heatAlert struct {
	Device string   `json:"device"`
	Alerts []string `json:"alerts"`
	Zones  []int    `json:"zones"`
}

type lostRig struct {
	t          *testing.T
	a          *installAPI
	stored     *tado.Install
	d          *daemon
	clock      *testClock
	url        string
	thermostat string
	logs       *bytes.Buffer
	level      int
	silent     bool   // the thermostat sends no report while the clock moves
	reports    uint16 // MIDs of the reports of the thermostat
}

// newLostRig starts the daemon of zone 3 at windowStart. dryRun false allows
// transmit; edit changes the engine configuration. The offline threshold is
// 20 minutes, so a thermostat that stays silent reads as offline within the 35
// minutes of the alarm.
func newLostRig(t *testing.T, dryRun bool, edit func(*tado.EmuConfig)) *lostRig {
	t.Helper()
	return newLostRigOwning(t, dryRun, edit)
}

// newLostRigOwning is newLostRig with the coordinator as the owner of the
// zones more too. Only zone 3 gets a program and a temperature.
func newLostRigOwning(t *testing.T, dryRun bool, edit func(*tado.EmuConfig), more ...int) *lostRig {
	t.Helper()
	logs := &bytes.Buffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a := newInstallAPIOn(t, windowInstall(t, func(in *tado.Install) {
		in.Options.ZoneOwners = map[int]string{3: tado.ZoneOwnerCoordinator}
		for _, zone := range more {
			in.Options.ZoneOwners[zone] = tado.ZoneOwnerCoordinator
		}
		offline := 20 * 60
		in.Options.OfflineAfterSec = &offline
	}))
	r := &lostRig{t: t, a: a, stored: loadStored(t, a), logs: logs}
	r.thermostat = wireOf(t, r.stored, "RU1000000001")
	r.start(windowStart, dryRun, edit)
	var view map[string]any
	if code := postJSON(t, http.MethodPut, r.url+"/api/zones/3/schedule",
		allDayProgram(map[string]any{"minute": 0, "setpoint_c": 19.5}), &view); code != http.StatusOK {
		t.Fatalf("schedule: code=%d %v", code, view)
	}
	r.tick()
	return r
}

// start runs a daemon on the stored database at time at. The daemon counts the
// silence of a device and the lost time of an observer from its start. Its
// queues start empty.
func (r *lostRig) start(at time.Time, dryRun bool, edit func(*tado.EmuConfig)) {
	r.t.Helper()
	r.clock = newTestClock(at)
	r.d, r.url = newWindowDaemonOn(r.t, r.stored, r.clock, r.a.store, dryRun, edit)
	if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
		r.d.started = r.clock.now()
		if err := r.d.restoreObserverReboots(); err != nil {
			return nil, err
		}
		return nil, r.d.restoreZoneObservers(e)
	}); err != nil {
		r.t.Fatal(err)
	}
	seedBlock(r.t, r.d, r.stored, earlyValve, 3)
	r.report()
	r.setTemp()
}

// setTemp posts the room temperature of zone 3, 0.5 C higher for each level.
func (r *lostRig) setTemp() {
	r.t.Helper()
	var view map[string]any
	if code := postJSON(r.t, http.MethodPost, r.url+"/api/zones/3/temperature",
		map[string]any{"tempC": 18 + float64(r.level)/2}, &view); code != http.StatusOK {
		r.t.Fatalf("temperature: code=%d %v", code, view)
	}
}

// report sends a battery report of the thermostat under lid=1: the reboot takes
// that id.
func (r *lostRig) report() {
	r.t.Helper()
	r.reports++
	feed(r.t, r.d, r.stored, "RU1000000001", false, tado.CoAPReq{
		Type: "CON", Code: "0.03", MID: 0x6000 + r.reports, Path: []string{"d", "RU1000000001", "sen"},
		Query:   []string{"lid=1"},
		Options: []tado.CoAPOption{{Num: 12, Val: []byte{42}}}, Payload: battery(3300).Encode(),
	})
}

func (r *lostRig) tick() {
	r.t.Helper()
	if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
		r.d.tickZoneOwners(e)
		r.d.tickHeatDemand(e)
		return nil, nil
	}); err != nil {
		r.t.Fatal(err)
	}
}

// advance moves the clock, lets the thermostat report unless it is silent, and
// runs the tick of the engine.
func (r *lostRig) advance(by time.Duration) {
	r.t.Helper()
	r.clock.advance(by)
	if !r.silent {
		r.report()
	}
	r.tick()
}

// register sends the registering GET of the thermostat under token.
func (r *lostRig) register(mid uint16, token ...byte) {
	r.t.Helper()
	// The owner serves the measure after a step, which a fresh temperature and a
	// minute give it.
	r.setTemp()
	r.advance(time.Minute)
	if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
		e.OnFrame(uplinkFrame(r.t, r.stored, "RU1000000001", true, tado.CoAPReq{
			Type: "CON", Code: "0.01", MID: mid, Token: token,
			Path: []string{"z", "p"}, Options: []tado.CoAPOption{{Num: 6, Val: []byte{}}},
		}))
		return nil, nil
	}); err != nil {
		r.t.Fatal(err)
	}
	r.tick()
}

// notify changes the temperature of zone 3, steps the controller after a
// minute, and returns the MID of the notification that went to the thermostat.
func (r *lostRig) notify() uint16 {
	r.t.Helper()
	r.level++
	r.setTemp()
	r.advance(time.Minute)
	var mid uint16
	for _, q := range r.queue() {
		if strings.HasPrefix(q.Desc, "zone notify") {
			mid = q.MID
		}
	}
	if mid == 0 {
		r.t.Fatalf("no notification queued to the thermostat: %+v", r.queue())
	}
	return mid
}

// notifications counts the notifications of the queue that wait to go out.
func (r *lostRig) notifications() int {
	r.t.Helper()
	n := 0
	for _, q := range r.queue() {
		if strings.HasPrefix(q.Desc, "zone notify") && !q.InFlight {
			n++
		}
	}
	return n
}

func (r *lostRig) queue() []tado.QueueEntry {
	r.t.Helper()
	v, err := r.d.do(func(e *tado.EmuState) (any, error) { return e.Queue(r.thermostat), nil })
	if err != nil {
		r.t.Fatal(err)
	}
	return v.([]tado.QueueEntry)
}

func (r *lostRig) reboots() int {
	r.t.Helper()
	n := 0
	for _, q := range r.queue() {
		if q.Kind == "reboot" {
			n++
		}
	}
	return n
}

// reset sends the empty RST that the thermostat answers a notification with.
func (r *lostRig) reset(mid uint16) {
	r.t.Helper()
	if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
		e.OnFrame(uplinkFrame(r.t, r.stored, "RU1000000001", true, tado.CoAPReq{
			Type: "RST", Code: "0.00", MID: mid, Token: []byte{},
		}))
		return nil, nil
	}); err != nil {
		r.t.Fatal(err)
	}
	r.tick()
}

// bridgeFrame feeds a Data frame that carries the source prefix of the
// coordinator: the commercial bridge transmits.
func (r *lostRig) bridgeFrame() {
	r.t.Helper()
	dev, err := r.stored.Resolve("RU1000000001")
	if err != nil {
		r.t.Fatal(err)
	}
	pkt, err := tado.BuildContextCoAP(tado.CoAPReq{
		Type: "CON", Code: "0.01", MID: 0x7c01, Token: []byte{0x01}, Path: []string{"z", "p"},
		SrcEUI: r.stored.CoordinatorEUI(), DstEUI: dev.WireEUI(),
	})
	if err != nil {
		r.t.Fatal(err)
	}
	frame, err := tado.BuildData(r.stored.NetworkKey(), 0x32, dev.WireEUI(), r.stored.CoordinatorEUI()[:5],
		tado.WrapAppPayload(pkt, 901, nil))
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
		e.OnFrame(frame.Bytes())
		if !e.BridgeSeen() {
			r.t.Error("the frame of the bridge was not taken as one")
		}
		return nil, nil
	}); err != nil {
		r.t.Fatal(err)
	}
}

// heatAlerts returns the alert names and the zones of the thermostat in
// /api/health.
func (r *lostRig) heatAlerts() (heatAlert, bool) {
	r.t.Helper()
	return r.alertsOf("RU1000000001")
}

// alertsOf returns the alert names and the zones of the device serial in
// /api/health.
func (r *lostRig) alertsOf(serial string) (heatAlert, bool) {
	r.t.Helper()
	var h struct {
		Alerts []heatAlert `json:"alerts"`
	}
	if code := getBounded(r.t, r.url+"/api/health", &h); code != http.StatusOK {
		r.t.Fatalf("GET /api/health: status %d", code)
	}
	for _, a := range h.Alerts {
		if a.Device == serial {
			return a, true
		}
	}
	return heatAlert{}, false
}

func (r *lostRig) lostDemand() bool {
	r.t.Helper()
	return r.lostDemandOf("RU1000000001")
}

// lostDemandOf reports whether the device serial holds the alert heatDemandLost.
func (r *lostRig) lostDemandOf(serial string) bool {
	r.t.Helper()
	a, ok := r.alertsOf(serial)
	if !ok {
		return false
	}
	for _, name := range a.Alerts {
		if name == "heatDemandLost" {
			return true
		}
	}
	return false
}

func (r *lostRig) observer() map[string]any {
	r.t.Helper()
	var zones map[string]any
	if code := getJSON(r.t, r.url+"/api/zones", &zones); code != http.StatusOK {
		r.t.Fatalf("zones: code=%d", code)
	}
	for _, z := range zones["declared"].([]any) {
		if zm := z.(map[string]any); zm["number"] == 3.0 {
			if obs, _ := zm["owner"].(map[string]any)["observers"].([]any); len(obs) == 1 {
				return obs[0].(map[string]any)
			}
		}
	}
	r.t.Fatalf("zone 3 has no single observer in %v", zones["declared"])
	return nil
}

func (r *lostRig) logged(substr string) int {
	r.t.Helper()
	// A read of the buffer after d.do: the engine wrote it before it answered.
	if _, err := r.d.do(func(*tado.EmuState) (any, error) { return nil, nil }); err != nil {
		r.t.Fatal(err)
	}
	return strings.Count(r.logs.String(), substr)
}

// lose registers the thermostat under a1, sends one notification, and has the
// thermostat reset it.
func (r *lostRig) lose() {
	r.t.Helper()
	r.register(0x7a01, 0xa1)
	r.reset(r.notify())
}

// TestHeatDemandAlarm: a reset notification marks the observer lost in the API
// at once. The alarm holds from 35 minutes after that, not before. A new
// registration clears both.
func TestHeatDemandAlarm(t *testing.T) {
	r := newLostRig(t, true, nil)
	r.lose()

	obs := r.observer()
	lostAt := r.clock.now()
	if obs["lost"] != true || obs["lostSince"] != lostAt.Format(time.RFC3339) || obs["token"] != "a1" {
		t.Errorf("observer = %v, want lost since %s under a1", obs, lostAt.Format(time.RFC3339))
	}
	if n := r.logged("warning: zone 3: hall reset a notification under tok=a1: it no longer observes the zone"); n != 1 {
		t.Errorf("the lost line was logged %d times, want 1:\n%s", n, r.logs)
	}
	if r.lostDemand() {
		t.Error("alarm right at the reset")
	}
	r.advance(34 * time.Minute)
	if r.lostDemand() {
		t.Error("alarm after 34 min")
	}
	if n := r.logged("has not observed the zone"); n != 0 {
		t.Errorf("the 35 min line was logged at 34 min")
	}
	r.advance(time.Minute)
	a, ok := r.heatAlerts()
	if !ok || len(a.Zones) != 1 || a.Zones[0] != 3 || !r.lostDemand() {
		t.Fatalf("alert after 35 min = %+v (%t), want heatDemandLost with zones [3]", a, ok)
	}
	r.advance(time.Minute)
	if n := r.logged("warning: zone 3: hall has not observed the zone for 35 min: the boiler does not follow this zone"); n != 1 {
		t.Errorf("the 35 min line was logged %d times, want once:\n%s", n, r.logs)
	}

	r.register(0x7a02, 0xb2)
	if r.lostDemand() {
		t.Error("alarm after a new registration")
	}
	if obs := r.observer(); obs["lost"] != false || obs["lostSince"] != nil || obs["token"] != "b2" {
		t.Errorf("observer after the registration = %v, want b2 and not lost", obs)
	}
	if n := r.logged("zone 3: hall observes the zone again after 37 min"); n != 1 {
		t.Errorf("the registration line was logged %d times, want 1:\n%s", n, r.logs)
	}
}

// TestHeatDemandSurvivesRestart: the lost mark is stored. After a restart the
// 35 minutes count from the start of the daemon, and no reboot goes out before
// that.
func TestHeatDemandSurvivesRestart(t *testing.T) {
	r := newLostRig(t, false, nil)
	r.lose()
	lostAt := r.clock.now()
	rows, err := r.a.store.ZoneObservers(t.Context())
	if err != nil || len(rows) != 1 || rows[0].LostMs != lostAt.UnixMilli() {
		t.Fatalf("stored observers = %+v (err %v), want the lost mark %d", rows, err, lostAt.UnixMilli())
	}

	restart := lostAt.Add(3 * time.Hour)
	r.start(restart, false, nil)
	r.tick()
	if obs := r.observer(); obs["lost"] != true || obs["lostSince"] != lostAt.Format(time.RFC3339) {
		t.Errorf("observer after the restart = %v, want lost since %s", obs, lostAt.Format(time.RFC3339))
	}
	r.advance(34 * time.Minute)
	if r.lostDemand() || r.reboots() != 0 {
		t.Errorf("34 min after the start: alarm %t, reboots %d, want neither", r.lostDemand(), r.reboots())
	}
	r.advance(time.Minute)
	if !r.lostDemand() || r.reboots() != 1 {
		t.Errorf("35 min after the start: alarm %t, reboots %d, want the alarm and one reboot", r.lostDemand(), r.reboots())
	}
}

// TestHeatDemandReboot: the alarm queues the reboot of the thermostat once.
// The reboot leaves the queue and the thermostat still registers nothing: the
// next reboot is queued 2 hours after the first, not at 119 minutes.
func TestHeatDemandReboot(t *testing.T) {
	r := newLostRig(t, false, nil)
	r.lose()
	r.advance(34 * time.Minute)
	if r.reboots() != 0 {
		t.Fatal("a reboot before the alarm")
	}
	r.advance(time.Minute)
	if r.reboots() != 1 || r.logged("warning: rebooting hall to restore its zone observations") != 1 {
		t.Fatalf("at 35 min: %d reboots queued, want 1:\n%s", r.reboots(), r.logs)
	}
	dropQueue(t, r.d, r.thermostat)
	for range 3 {
		r.advance(30 * time.Minute)
	}
	r.advance(29 * time.Minute)
	if r.reboots() != 0 || r.logged("rebooting hall") != 1 {
		t.Errorf("119 min later: %d reboots queued and %d reboot lines, want 0 and 1", r.reboots(), r.logged("rebooting hall"))
	}
	r.advance(time.Minute)
	if r.reboots() != 1 || r.logged("rebooting hall") != 2 {
		t.Errorf("2 h later: %d reboots queued and %d reboot lines, want 1 and 2:\n%s", r.reboots(), r.logged("rebooting hall"), r.logs)
	}
}

// TestHeatDemandRebootNotQueuedTwice: a reboot that the thermostat does not
// answer stays in the queue. No second one is queued behind it after 2 hours.
// The next one is queued when the first has left the queue.
func TestHeatDemandRebootNotQueuedTwice(t *testing.T) {
	r := newLostRig(t, false, nil)
	r.lose()
	r.advance(35 * time.Minute)
	if r.reboots() != 1 {
		t.Fatalf("at 35 min: %d reboots queued, want 1", r.reboots())
	}
	for range 4 {
		r.advance(30 * time.Minute)
	}
	if r.reboots() != 1 || r.logged("rebooting hall") != 1 {
		t.Fatalf("2 h later: %d reboots queued and %d reboot lines, want 1 and 1: %+v", r.reboots(), r.logged("rebooting hall"), r.queue())
	}
	dropQueue(t, r.d, r.thermostat)
	r.advance(time.Minute)
	if r.reboots() != 1 || r.logged("rebooting hall") != 2 {
		t.Errorf("with the queue empty: %d reboots queued and %d reboot lines, want 1 and 2", r.reboots(), r.logged("rebooting hall"))
	}
}

// TestHeatDemandRebootLimitSurvivesRestart: the time of the automatic reboot
// is stored. The daemon restarts 10 minutes after it with the observer still
// lost: the alarm holds again 35 minutes after the start, and the next reboot
// waits for 2 hours after the first.
func TestHeatDemandRebootLimitSurvivesRestart(t *testing.T) {
	r := newLostRig(t, false, nil)
	r.lose()
	r.advance(35 * time.Minute)
	if r.logged("rebooting hall") != 1 {
		t.Fatalf("no first reboot:\n%s", r.logs)
	}
	first := r.clock.now()
	stored, err := r.a.store.ObserverReboots(t.Context())
	if err != nil || len(stored) != 1 || stored[r.thermostat] != first.UnixMilli() {
		t.Fatalf("stored reboots = %v (err %v), want %s at %d", stored, err, r.thermostat, first.UnixMilli())
	}

	r.start(first.Add(10*time.Minute), false, nil)
	r.tick()
	for range 7 {
		r.advance(5 * time.Minute)
	}
	if !r.lostDemand() || r.reboots() != 0 || r.logged("rebooting hall") != 1 {
		t.Fatalf("35 min after the start: alarm %t, %d reboots queued, %d reboot lines, want the alarm and no second reboot",
			r.lostDemand(), r.reboots(), r.logged("rebooting hall"))
	}
	for r.clock.now().Before(first.Add(119 * time.Minute)) {
		r.advance(min(10*time.Minute, first.Add(119*time.Minute).Sub(r.clock.now())))
	}
	if r.reboots() != 0 || r.logged("rebooting hall") != 1 {
		t.Errorf("119 min after the first reboot: %d reboots queued, %d reboot lines, want 0 and 1", r.reboots(), r.logged("rebooting hall"))
	}
	r.advance(time.Minute)
	if r.reboots() != 1 || r.logged("rebooting hall") != 2 {
		t.Errorf("2 h after the first reboot: %d reboots queued, %d reboot lines, want 1 and 2:\n%s", r.reboots(), r.logged("rebooting hall"), r.logs)
	}
}

// TestHeatDemandValveIsNotRebooted: a lost observer that is not a wall
// thermostat raises the alert on its device, and gets no reboot.
func TestHeatDemandValveIsNotRebooted(t *testing.T) {
	r := newLostRig(t, false, nil)
	valve := wireOf(t, r.stored, earlyValve)
	at := r.clock.now()
	if err := r.a.store.SetZoneObservers(t.Context(), []storedZoneObserver{
		{Zone: 3, Target: valve, Token: "a1", Seq: 1, NotifiedMs: at.UnixMilli(), LostMs: at.UnixMilli()},
	}); err != nil {
		t.Fatal(err)
	}
	r.start(at.Add(time.Minute), false, nil)
	r.tick()
	r.advance(34 * time.Minute)
	if r.lostDemandOf(earlyValve) {
		t.Error("alarm on the valve after 34 min")
	}
	r.advance(time.Minute)
	if a, _ := r.alertsOf(earlyValve); !r.lostDemandOf(earlyValve) || !slices.Equal(a.Zones, []int{3}) {
		t.Errorf("alert of the valve = %+v, want heatDemandLost with zones [3]", a)
	}
	r.advance(time.Minute)
	v, err := r.d.do(func(e *tado.EmuState) (any, error) { return e.Queue(valve), nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range v.([]tado.QueueEntry) {
		if q.Kind == "reboot" {
			t.Errorf("a reboot is queued to the valve: %+v", q)
		}
	}
	if r.reboots() != 0 || r.logged("warning: rebooting") != 0 {
		t.Errorf("%d reboots queued to the thermostat, %d reboot lines, want none", r.reboots(), r.logged("warning: rebooting"))
	}
	if n := r.logged("office holds lost zone observations and is not rebooted: only a wall thermostat is rebooted"); n != 1 {
		t.Errorf("the reason was logged %d times, want once:\n%s", n, r.logs)
	}
}

// TestHeatDemandTokenTaken: the thermostat registers zone 3 under the token
// that its observer of zone 5 holds. The log names the cause, and the observer
// of zone 5 is lost.
func TestHeatDemandTokenTaken(t *testing.T) {
	r := newLostRigOwning(t, true, nil, 5)
	seedBlock(t, r.d, r.stored, "VA1000000006", 5)
	var view map[string]any
	if code := postJSON(t, http.MethodPut, r.url+"/api/zones/5/schedule",
		allDayProgram(map[string]any{"minute": 0, "setpoint_c": 19.5}), &view); code != http.StatusOK {
		t.Fatalf("schedule: code=%d %v", code, view)
	}
	if code := postJSON(t, http.MethodPost, r.url+"/api/zones/5/temperature", map[string]any{"tempC": 18.0}, &view); code != http.StatusOK {
		t.Fatalf("temperature: code=%d %v", code, view)
	}
	r.setTemp()
	r.advance(time.Minute)
	get := func(path string, mid uint16) {
		t.Helper()
		if _, err := r.d.do(func(e *tado.EmuState) (any, error) {
			e.OnFrame(uplinkFrame(t, r.stored, "RU1000000001", true, tado.CoAPReq{
				Type: "CON", Code: "0.01", MID: mid, Token: []byte{0x04},
				Path: []string{path}, Options: []tado.CoAPOption{{Num: 6, Val: []byte{}}},
			}))
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		r.tick()
	}
	get("z05", 0x7a01)
	if n := r.logged("zone 5 owner: a205 observes z05 tok=04"); n != 1 {
		t.Fatalf("the registration of zone 5 was logged %d times, want 1:\n%s", n, r.logs)
	}
	get("z03", 0x7a02)
	if n := r.logged("warning: zone 5: hall no longer observes the zone: its token 04 now belongs to zone 3"); n != 1 {
		t.Errorf("the token line was logged %d times, want 1:\n%s", n, r.logs)
	}
	if n := r.logged("reset a notification"); n != 0 {
		t.Errorf("%d reset lines, want none", n)
	}
	if obs := r.observer(); obs["lost"] != false || obs["token"] != "04" {
		t.Errorf("observer of zone 3 = %v, want 04 and not lost", obs)
	}
	rows, err := r.a.store.ZoneObservers(t.Context())
	if err != nil || len(rows) != 2 || rows[0].Zone != 3 || rows[0].LostMs != 0 || rows[1].Zone != 5 || rows[1].LostMs == 0 {
		t.Errorf("stored observers = %+v (err %v), want zone 3 not lost and zone 5 lost", rows, err)
	}
}

// TestHeatDemandRebootBlocked: no reboot with automatic writes off, with
// transmit off, with the commercial bridge on the air, or on an offline device.
// The reason is logged once.
func TestHeatDemandRebootBlocked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dryRun bool
		edit   func(*tado.EmuConfig)
		reason string
		silent bool
		bridge bool // a frame of the commercial bridge is heard
	}{
		{"no auto queue", false, func(c *tado.EmuConfig) { c.NoAutoQueue = true }, "automatic writes are off", false, false},
		{"transmit off", true, nil, "transmit is not allowed", false, false},
		{"bridge seen", false, nil, "transmit is not allowed", false, true},
		{"offline", false, nil, "the device is offline", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLostRig(t, tc.dryRun, tc.edit)
			r.lose()
			r.silent = tc.silent
			if tc.bridge {
				r.bridgeFrame()
			}
			for range 5 {
				r.advance(10 * time.Minute)
			}
			if !r.lostDemand() {
				t.Fatal("no alarm after 50 min")
			}
			if r.reboots() != 0 || r.logged("rebooting hall") != 0 {
				t.Errorf("%d reboots queued, want none", r.reboots())
			}
			if n := r.logged("hall holds lost zone observations and is not rebooted: " + tc.reason); n != 1 {
				t.Errorf("the reason was logged %d times, want once:\n%s", n, r.logs)
			}
		})
	}
}

// TestHeatDemandIncident: the thermostat registers, loses its subscription,
// and answers the notifications with an RST. After 35 minutes the alarm holds
// and the reboot is queued. The rebooted thermostat registers again and the
// alarm clears.
func TestHeatDemandIncident(t *testing.T) {
	r := newLostRig(t, false, nil)
	r.register(0x7a01, 0xa1)
	r.notify()
	first := r.notify()
	if n := r.logged("reset a notification"); n != 0 {
		t.Fatalf("a reset line before any RST:\n%s", r.logs)
	}
	r.reset(first)
	// A lost observer gets no more notifications.
	for range 4 {
		r.level++
		r.setTemp()
		r.advance(time.Minute)
		if n := r.notifications(); n != 0 {
			t.Fatalf("%d notifications queued to a lost observer: %+v", n, r.queue())
		}
	}
	r.advance(30 * time.Minute)
	if r.lostDemand() || r.reboots() != 0 {
		t.Fatalf("alarm %t, reboots %d before 35 min", r.lostDemand(), r.reboots())
	}
	r.advance(time.Minute)
	if !r.lostDemand() || r.reboots() != 1 {
		t.Fatalf("alarm %t, reboots %d at 35 min, want both", r.lostDemand(), r.reboots())
	}
	r.register(0x7a02, 0xc3)
	if r.lostDemand() {
		t.Error("the alarm holds after the thermostat registered again")
	}
	r.notify()
}
