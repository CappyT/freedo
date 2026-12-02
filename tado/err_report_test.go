package tado

import "testing"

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
