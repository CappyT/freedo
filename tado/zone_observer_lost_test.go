package tado

import (
	"testing"
	"time"
)

// lostRig is a coordinator that owns zone 4 of the synthetic installation, with
// the wall thermostat as the observer and the valve of the zone as another node.
type lostRig struct {
	t     *testing.T
	in    *Install
	e     *EmuState
	now   time.Time
	ru    *Device
	va    *Device
	key   string
	level int
}

func newLostRig(t *testing.T) *lostRig {
	t.Helper()
	in := synthInstall(t)
	in.Options.ZoneOwners = map[int]string{4: ZoneOwnerCoordinator}
	r := &lostRig{t: t, in: in, now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return r.now }
	r.e = NewEmu(cfg, nil)
	var err error
	if r.ru, err = in.Resolve("RU0000000001"); err != nil {
		t.Fatal(err)
	}
	if r.va, err = in.Resolve("VA0000000001"); err != nil {
		t.Fatal(err)
	}
	r.key = hexEUI(r.ru.WireEUI())
	r.e.SetZoneMeasure(4, r.measure())
	return r
}

// measure is a body that differs at each level, so each call of notify sends.
func (r *lostRig) measure() []byte { return ZoneMeasureBody(19+float64(r.level)/10, 40, 500) }

// register sends the registering GET of the thermostat under token.
func (r *lostRig) register(mid uint16, token byte) {
	r.t.Helper()
	m := synthAnswer(r.t, r.in, r.e.OnFrame(synthZoneUplink(r.t, r.in, r.ru.WireEUI(), CoAPReq{
		Type: "CON", Code: "0.01", MID: mid, Token: []byte{token}, Path: []string{"z04"},
		Options: []CoAPOption{{Num: 6, Val: []byte{}}},
	})), mid)
	if _, ok := m.Option(6); !ok {
		r.t.Fatalf("registration under %02x got no Observe: %s", token, m.Code)
	}
}

// notify changes the measure and sends the notification, and returns its MID.
func (r *lostRig) notify() uint16 {
	r.t.Helper()
	r.level++
	r.e.SetZoneMeasure(4, r.measure())
	if n := r.e.NotifyZoneObservers(4); len(n) != 1 {
		r.t.Fatalf("notified = %+v, want one observer", n)
	}
	q := r.e.queue[r.key]
	return q[len(q)-1].mid
}

// onAir sends the head of the queue of the thermostat.
func (r *lostRig) onAir() {
	r.t.Helper()
	if _, ok, err := r.e.NextQueuedDownlink(r.key); err != nil || !ok {
		r.t.Fatalf("dispatch ok=%t err=%v", ok, err)
	}
}

// reset sends an empty RST of dev under mid.
func (r *lostRig) reset(dev *Device, mid uint16) {
	r.t.Helper()
	r.e.OnFrame(synthZoneUplink(r.t, r.in, dev.WireEUI(), CoAPReq{
		Type: "RST", Code: "0.00", MID: mid, Token: []byte{},
	}))
}

// queueShape lists, in queue order, whether each notification of the thermostat
// is on the air.
func (r *lostRig) queueShape() []bool {
	r.t.Helper()
	out := []bool{}
	for _, d := range r.e.queue[r.key] {
		if d.kind == "zone" {
			out = append(out, d.inFlight)
		}
	}
	return out
}

func (r *lostRig) observer() ZoneObserver {
	r.t.Helper()
	obs := r.e.ZoneObservers(4)
	if len(obs) != 1 {
		r.t.Fatalf("observers = %+v, want one", obs)
	}
	return obs[0]
}

// TestResetNotificationMarksObserverLost: the thermostat answers a notification
// under a token it no longer holds with an empty RST of the same MID
// (coap_sub_notify_dispatch@0x21930). The observer of that token is lost: it
// gets no more notifications, the ones queued and not on the air are dropped,
// and one event tells the daemon.
func TestResetNotificationMarksObserverLost(t *testing.T) {
	r := newLostRig(t)
	r.register(0x7a01, 0xa1)
	first := r.notify()
	r.onAir()
	r.notify() // waits behind the one on the air
	if got := r.queueShape(); len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("queue before the reset = %v, want a notification on the air and a newer one behind it", got)
	}

	r.now = r.now.Add(time.Minute)
	r.reset(r.ru, first)

	o := r.observer()
	if !o.Lost || !o.LostSince.Equal(r.now) {
		t.Errorf("observer = %+v, want lost since %s", o, r.now)
	}
	if got := r.queueShape(); len(got) != 1 || !got[0] {
		t.Errorf("queue after the reset = %v, want the notification on the air alone", got)
	}
	r.level++
	r.e.SetZoneMeasure(4, r.measure())
	if n := r.e.NotifyZoneObservers(4); len(n) != 0 {
		t.Errorf("a lost observer was notified: %+v", n)
	}
	r.now = r.now.Add(zoneNotifyEvery)
	if n := r.e.NotifyZoneObservers(4); len(n) != 0 {
		t.Errorf("a lost observer was notified at the refresh: %+v", n)
	}
	evs := r.e.TakeObserverEvents()
	if len(evs) != 1 || !evs[0].Lost || evs[0].Zone != 4 || evs[0].Token != "a1" || evs[0].Device != r.e.name(r.ru.WireEUI()) {
		t.Errorf("events = %+v, want one lost event of zone 4 under a1", evs)
	}

	// The same RST again, as a retransmission, changes nothing and adds no event.
	lostAt := o.LostSince
	r.now = r.now.Add(time.Minute)
	r.reset(r.ru, first)
	if got := r.observer(); !got.LostSince.Equal(lostAt) {
		t.Errorf("a second RST moved lostSince to %s, want %s", got.LostSince, lostAt)
	}
	if evs := r.e.TakeObserverEvents(); len(evs) != 0 {
		t.Errorf("a second RST gave events %+v", evs)
	}
}

// TestResetIgnoredWhenItProvesNothing: an RST for an older token, for a MID
// the daemon did not send, from another node, or older than the memory, and
// anything that is not an empty RST, leaves the observer alone.
func TestResetIgnoredWhenItProvesNothing(t *testing.T) {
	r := newLostRig(t)
	r.register(0x7a01, 0xa1)
	old := r.notify()
	r.register(0x7a02, 0xb2) // a new registration: a1 is no longer the token
	current := r.notify()

	r.reset(r.ru, old)
	r.reset(r.ru, current^0x5555)
	r.reset(r.va, current)
	for what, req := range map[string]CoAPReq{
		"an empty ACK": {Type: "ACK", Code: "0.00", MID: current, Token: []byte{}},
		"a 2.05 ACK":   {Type: "ACK", Code: "2.05", MID: current, Token: []byte{0xb2}},
	} {
		r.e.OnFrame(synthZoneUplink(t, r.in, r.ru.WireEUI(), req))
		if o := r.observer(); o.Lost {
			t.Errorf("%s marked the observer lost", what)
		}
	}
	if o := r.observer(); o.Lost || o.Token != "b2" {
		t.Errorf("observer = %+v, want b2 not lost", o)
	}
	if evs := r.e.TakeObserverEvents(); len(evs) != 0 {
		t.Errorf("events = %+v, want none", evs)
	}

	r.now = r.now.Add(notifyAge + time.Second)
	r.reset(r.ru, current)
	if o := r.observer(); o.Lost {
		t.Error("an RST after the memory aged out marked the observer lost")
	}
}

// TestResetMemoryKeepsTheLastSixteen: the MIDs of the last 16 notifications of
// a requester are remembered.
func TestResetMemoryKeepsTheLastSixteen(t *testing.T) {
	r := newLostRig(t)
	r.register(0x7a01, 0xa1)
	var mids []uint16
	for range notifyKeep + 1 {
		mids = append(mids, r.notify())
	}
	r.reset(r.ru, mids[0])
	if o := r.observer(); o.Lost {
		t.Fatal("the 17th notification back is still remembered")
	}
	r.reset(r.ru, mids[1])
	if o := r.observer(); !o.Lost {
		t.Fatal("the 16th notification back is forgotten")
	}
}

// TestNewRegistrationClearsLostObserver: a new registration clears the lost
// mark, drops the queued notifications of the old token that are not on the
// air, and tells the daemon how long the observer was lost. A notification on
// the air stays.
func TestNewRegistrationClearsLostObserver(t *testing.T) {
	r := newLostRig(t)
	r.register(0x7a01, 0xa1)
	first := r.notify()
	r.onAir()
	r.notify() // queued behind the one on the air
	r.now = r.now.Add(time.Minute)
	r.reset(r.ru, first)
	r.e.TakeObserverEvents()

	r.now = r.now.Add(19 * time.Minute)
	r.register(0x7a02, 0xb2)
	o := r.observer()
	if o.Lost || !o.LostSince.IsZero() || o.Token != "b2" {
		t.Errorf("observer after the registration = %+v, want b2 and not lost", o)
	}
	if got := r.queueShape(); len(got) != 1 || !got[0] {
		t.Errorf("queue = %v, want the notification on the air alone", got)
	}
	evs := r.e.TakeObserverEvents()
	if len(evs) != 1 || evs[0].Lost || evs[0].Zone != 4 || evs[0].After != 19*time.Minute {
		t.Errorf("events = %+v, want one event of zone 4 after 19 min", evs)
	}
	r.level++
	r.e.SetZoneMeasure(4, r.measure())
	if n := r.e.NotifyZoneObservers(4); len(n) != 1 || n[0].Token != "b2" {
		t.Errorf("notified = %+v, want the observer again under b2", n)
	}
}

// TestNewRegistrationDropsQueuedNotificationOfOldToken: with no lost mark, a new
// registration still drops the queued notifications of the old token, and
// gives no event.
func TestNewRegistrationDropsQueuedNotificationOfOldToken(t *testing.T) {
	r := newLostRig(t)
	r.register(0x7a01, 0xa1)
	r.notify()
	r.onAir()
	r.notify()
	r.register(0x7a02, 0xb2)
	if got := r.queueShape(); len(got) != 1 || !got[0] {
		t.Errorf("queue = %v, want the notification on the air alone", got)
	}
	if evs := r.e.TakeObserverEvents(); len(evs) != 0 {
		t.Errorf("events = %+v, want none for an observer that was not lost", evs)
	}
}

// TestResetSurvivesRestoredObserver: a restored observer keeps its lost mark.
func TestResetSurvivesRestoredObserver(t *testing.T) {
	r := newLostRig(t)
	lostAt := r.now.Add(-time.Hour)
	if !r.e.RestoreZoneObserver(4, r.ru.WireEUI(), []byte{0xa1}, 7, r.now.Add(-2*time.Hour), lostAt) {
		t.Fatal("the observer was not restored")
	}
	o := r.observer()
	if !o.Lost || !o.LostSince.Equal(lostAt) {
		t.Errorf("observer = %+v, want lost since %s", o, lostAt)
	}
	r.level++
	r.e.SetZoneMeasure(4, r.measure())
	if n := r.e.NotifyZoneObservers(4); len(n) != 0 {
		t.Errorf("a restored lost observer was notified: %+v", n)
	}
}
