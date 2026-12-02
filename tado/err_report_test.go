package tado

import (
	"testing"
	"time"
)

// TestErrReportRecorded: a PUT d/<serial>/err gives one report with the tags
// and the hex of each value, in order. Another resource, and a GET of d/err,
// give none.
func TestErrReportRecorded(t *testing.T) {
	in := synthInstall(t)
	e := NewEmu(in.EmuConfig(), nil)
	ru, err := in.Resolve("RU0000000001")
	if err != nil {
		t.Fatal(err)
	}
	send := func(mid uint16, code, resource string, payload []byte) {
		t.Helper()
		e.OnFrame(synthZoneUplink(t, in, ru.WireEUI(), CoAPReq{
			Type: "CON", Code: code, MID: mid, Token: []byte{byte(mid)}, Path: []string{"d", "RU0000000001", resource},
			Options: []CoAPOption{{Num: 12, Val: []byte{42}}}, Payload: payload,
		}))
	}
	body := append(TLV{Tag: "01a3", Val: []byte{0, 0x80, 0, 4}}.Encode(), TLV{Tag: "1010", Val: []byte{1, 2}}.Encode()...)
	send(0x7b01, "0.03", "err", body)
	send(0x7b02, "0.03", "sen", TLV{Tag: "0162", Val: []byte{0x0c, 0xe4}}.Encode())
	send(0x7b03, "0.01", "err", nil)

	got := e.TakeErrReports()
	if len(got) != 1 {
		t.Fatalf("reports = %+v, want one", got)
	}
	if got[0].Path != "d/RU0000000001/err" || got[0].Body != "01a3=00800004 1010=0102" {
		t.Errorf("report = %+v, want d/RU0000000001/err with 01a3=00800004 1010=0102", got[0])
	}
	if again := e.TakeErrReports(); len(again) != 0 {
		t.Errorf("a second take = %+v, want none", again)
	}
}

// TestErrReportOnceAndOnlyToTheCoordinator: a CoAP retransmission of the PUT,
// the same message in a new frame, gives no second report, and a new MID does.
// A PUT d/<serial>/err to another node gives none, as a relayed hop or as an
// overheard frame.
func TestErrReportOnceAndOnlyToTheCoordinator(t *testing.T) {
	in := synthInstall(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := in.EmuConfig()
	cfg.Now = func() time.Time { return now }
	e := NewEmu(cfg, nil)
	ru, err := in.Resolve("RU0000000001")
	if err != nil {
		t.Fatal(err)
	}
	va, err := in.Resolve("VA0000000001")
	if err != nil {
		t.Fatal(err)
	}
	put := func(mid uint16) CoAPReq {
		return CoAPReq{
			Type: "CON", Code: "0.03", MID: mid, Token: []byte{byte(mid)}, Path: []string{"d", "RU0000000001", "err"},
			Options: []CoAPOption{{Num: 12, Val: []byte{42}}}, Payload: TLV{Tag: "01a3", Val: []byte{0, 0x80, 0, 4}}.Encode(),
		}
	}
	reports := func() int { return len(e.TakeErrReports()) }

	e.OnFrame(synthZoneUplink(t, in, ru.WireEUI(), put(0x7b01)))
	if n := reports(); n != 1 {
		t.Fatalf("%d reports of the first PUT, want 1", n)
	}
	// Past macDuplicateWindow the copy is a CoAP retransmission, not a MAC retry.
	now = now.Add(macDuplicateWindow + time.Second)
	e.OnFrame(synthZoneUplink(t, in, ru.WireEUI(), put(0x7b01)))
	if n := reports(); n != 0 {
		t.Errorf("%d reports of a CoAP retransmission, want 0", n)
	}
	e.OnFrame(synthZoneUplink(t, in, ru.WireEUI(), put(0x7b02)))
	if n := reports(); n != 1 {
		t.Errorf("%d reports of a new MID, want 1", n)
	}

	e.OnFrame(synthZonePush(t, in, ru.WireEUI(), va.WireEUI(), put(0x7b03)))
	if n := reports(); n != 0 {
		t.Errorf("%d reports of a PUT relayed to the valve, want 0", n)
	}
	r := put(0x7b04)
	r.SrcEUI, r.DstEUI = ru.WireEUI(), va.WireEUI()
	pkt, err := BuildContextCoAP(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := BuildData(in.NetworkKey(), 0x44, va.WireEUI(), ru.WireEUI()[:5], WrapAppPayload(pkt, 801, nil))
	if err != nil {
		t.Fatal(err)
	}
	e.OnFrame(f.Bytes())
	if n := reports(); n != 0 {
		t.Errorf("%d reports of an overheard PUT to the valve, want 0", n)
	}
}
