package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"freedo/internal/radio"
	"freedo/tado"
)

type configWriteAnswer struct {
	Queued    bool `json:"queued"`
	Unchanged bool `json:"unchanged"`
	Served    bool `json:"served"`
	Reread    bool `json:"reread"`
	Pending   int  `json:"pending"`
}

// TestConfigWriteAnswersUnchanged: a d/config write that leaves the document of a
// valve as it is queues nothing, and the answer says so instead of queued.
// POST .../config/resend then queues the unchanged document, and a wall thermostat
// gets the re-read trigger.
func TestConfigWriteAnswersUnchanged(t *testing.T) {
	in := defaultInstall
	emu := tado.NewEmu(in.EmuConfig(), tado.NewUnhandledLogger(io.Discard))
	d := newDaemon(defaultInstall, emu, radio.NewMock(nil), true, "mock")
	ctx, cancel := context.WithCancel(context.Background())
	go d.run(ctx)
	srv := httptest.NewServer(d.mux())
	t.Cleanup(func() {
		srv.Close()
		cancel()
	})
	post := func(path string, body map[string]any) configWriteAnswer {
		t.Helper()
		var got configWriteAnswer
		if code := postJSON(t, http.MethodPost, srv.URL+path, body, &got); code != http.StatusOK {
			t.Fatalf("%s: status %d", path, code)
		}
		return got
	}

	const valve = "VA1000000005"
	if got := post("/api/nodes/"+valve+"/config", map[string]any{"tempUnitF": true, "id": 10}); !got.Queued || got.Unchanged {
		t.Fatalf("first write = %+v, want queued", got)
	}
	deliver(t, d, in, valve)
	if got := post("/api/nodes/"+valve+"/config", map[string]any{"tempUnitF": true, "id": 10}); got.Queued || !got.Unchanged || got.Pending != 0 {
		t.Fatalf("same write again = %+v, want unchanged and nothing queued", got)
	}

	if got := post("/api/nodes/"+valve+"/config/resend", map[string]any{"id": 10}); !got.Queued || got.Unchanged || got.Pending != 1 {
		t.Fatalf("resend = %+v, want one queued write", got)
	}
	v, err := d.do(func(e *tado.EmuState) (any, error) { return e.Queue(valve), nil })
	if err != nil {
		t.Fatal(err)
	}
	queue := v.([]tado.QueueEntry)
	if len(queue) != 1 || queue[0].Kind != "config" || !strings.Contains(queue[0].Desc, "unchanged document") {
		t.Fatalf("queue after the resend = %+v", queue)
	}
	tags := deliver(t, d, in, valve)
	if tags["013f"] != "01" {
		t.Errorf("resent document 013f = %q, want the unit that the valve holds (01)", tags["013f"])
	}

	const thermostat = "RU1000000001"
	if got := post("/api/nodes/"+thermostat+"/config/resend", map[string]any{}); !got.Served || !got.Reread || got.Queued {
		t.Fatalf("thermostat resend = %+v, want served with a re-read trigger", got)
	}
	if got := post("/api/nodes/"+thermostat+"/config/resend", nil); !got.Served || !got.Reread || got.Pending != 1 {
		t.Fatalf("second thermostat resend = %+v, want the one waiting trigger", got)
	}
}
