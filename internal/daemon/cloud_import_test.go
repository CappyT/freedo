package daemon

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"freedo/tado"
)

func cloudBlock(day, start string, c any) map[string]any {
	return map[string]any{"day_type": day, "start": start, "temperature_c": c}
}

// cloudHome is a synthetic home: a room with every setting and a three day
// timetable with an off block, and a room with a timetable alone.
func cloudHome() map[string]any {
	return map[string]any{"timezone": "Europe/Rome", "zones": []map[string]any{
		{
			"id": 7, "name": "Lounge", "type": "HEATING",
			"open_window": map[string]any{"enabled": false, "duration_sec": 1200}, "early_start": true,
			"device_overlay_end": map[string]any{"type": "TIMER", "duration_sec": 3600}, "away_temperature_c": 15.5,
			"blocks": []map[string]any{
				cloudBlock("SUNDAY", "00:00", 17), cloudBlock("SATURDAY", "00:00", 18),
				cloudBlock("MONDAY_TO_FRIDAY", "07:30", 21.5), cloudBlock("MONDAY_TO_FRIDAY", "00:00", 16),
				cloudBlock("MONDAY_TO_FRIDAY", "23:00", nil),
			},
		},
		{"id": 9, "name": "Study", "type": "HEATING", "blocks": []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "00:00", 19)}},
	}}
}

func TestCloudImport(t *testing.T) {
	a := newInstallAPI(t)
	a.mutate(http.MethodPost, "/api/install/zones", map[string]any{"number": 4, "name": "study", "kind": "heating"})

	code, preview := a.call(http.MethodPost, "/api/install/import/preview", cloudHome())
	if code != http.StatusOK {
		t.Fatalf("preview: %d %v", code, preview)
	}
	zones := preview["zones"].([]any)
	lounge, study := zones[0].(map[string]any), zones[1].(map[string]any)
	if lounge["number"] != 5.0 || lounge["create"] != true || study["number"] != 4.0 || study["create"] != false {
		t.Fatalf("preview zones = %v, want a new zone 5 and the declared zone 4", zones)
	}
	if code, _ := a.call(http.MethodGet, "/api/install/zones/5", nil); code != http.StatusNotFound {
		t.Fatalf("the preview wrote zone 5: %d", code)
	}

	if code, out := a.call(http.MethodPost, "/api/install/import", cloudHome()); code != http.StatusOK {
		t.Fatalf("import: %d %v", code, out)
	}
	in := a.d.inst.Load()
	z, err := in.ZoneByNumber(5)
	if err != nil {
		t.Fatal(err)
	}
	if z.Name != "Lounge" || z.OpenWindowEnabled() || z.OpenWindowSeconds() != 1200 || !in.Options.EarlyStart(5) ||
		in.Options.DeviceOverlayEnd(5) != (tado.OverlayEnd{Mode: tado.OverlayEndTimer, DurationSec: 3600}) ||
		in.Options.AwayTemperatures[5] != 15.5 || in.Options.Timezone != "Europe/Rome" {
		t.Errorf("zone 5 = %+v, options = %+v", z, in.Options)
	}
	if z, _ := in.ZoneByNumber(4); z.Name != "study" {
		t.Errorf("zone 4 is now %q, want its own name kept", z.Name)
	}
	_, got := a.call(http.MethodGet, "/api/zones/5/schedule", nil)
	week := got["programs"].([]any)[0].(map[string]any)
	point := func(minute, c float64, on bool) any {
		return map[string]any{"minute": minute, "setpoint_c": c, "enabled": on}
	}
	if want := []any{point(0, 16, true), point(450, 21.5, true), point(1380, 5, false)}; !reflect.DeepEqual(week["entries"], want) {
		t.Errorf("working week = %v, want %v", week["entries"], want)
	}

	// A second import updates the same rooms.
	if code, out := a.call(http.MethodPost, "/api/install/import", cloudHome()); code != http.StatusOK || len(a.d.inst.Load().Zones) != 2 {
		t.Errorf("second import: %d %v, %d zones", code, out, len(a.d.inst.Load().Zones))
	}
}

// TestCloudImportRefusals: one bad value refuses the whole snapshot before a write.
func TestCloudImportRefusals(t *testing.T) {
	for _, tc := range []struct {
		what string
		edit func(home, lounge map[string]any)
		msg  string
	}{
		{"hot room", func(_, z map[string]any) {
			z["blocks"] = []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "00:00", 30)}
		}, "within 5..25"},
		{"missing day", func(_, z map[string]any) {
			z["blocks"] = []map[string]any{cloudBlock("SUNDAY", "00:00", 18)}
		}, "all seven day bits"},
		{"late first block", func(_, z map[string]any) {
			z["blocks"] = []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "01:00", 18)}
		}, "minute 0"},
		{"bad time", func(_, z map[string]any) {
			z["blocks"] = []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "24:00", 18)}
		}, "is not a time"},
		{"away", func(_, z map[string]any) { z["away_temperature_c"] = 2 }, "within 5..25"},
		{"end rule", func(_, z map[string]any) { z["device_overlay_end"] = map[string]any{"type": "TIMER"} }, "duration_sec"},
		{"type", func(_, z map[string]any) { z["type"] = "AIR_CONDITIONING" }, "is unknown"},
		{"same name", func(_, z map[string]any) { z["name"] = " STUDY " }, "the same zone"},
		{"away decimals", func(_, z map[string]any) { z["away_temperature_c"] = 15.125 }, "two decimal places"},
		{"number", func(_, z map[string]any) { z["number"] = 9 }, "zone 9 is declared"},
		{"number of another kind", func(_, z map[string]any) { z["number"], z["type"], z["blocks"] = 4, "HOT_WATER", nil }, "hotwater zone 4"},
		{"too many rooms", func(h, _ map[string]any) {
			zones := h["zones"].([]map[string]any)
			for i := len(zones); i < 40; i++ {
				zones = append(zones, map[string]any{"id": 100 + i, "name": fmt.Sprintf("Room %d", i), "type": "HEATING"})
			}
			h["zones"] = zones
		}, "zone"},
		{"timezone", func(h, _ map[string]any) { h["timezone"] = "Nowhere/Here" }, "timezone"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			a := newInstallAPI(t)
			a.mutate(http.MethodPost, "/api/install/zones", map[string]any{"number": 4, "name": "study", "kind": "heating"})
			home := cloudHome()
			tc.edit(home, home["zones"].([]map[string]any)[0])
			for _, path := range []string{"/api/install/import/preview", "/api/install/import"} {
				code, out := a.call(http.MethodPost, path, home)
				if msg, _ := out["error"].(string); code != http.StatusBadRequest || !strings.Contains(msg, tc.msg) {
					t.Errorf("%s = %d %v, want 400 with %q", path, code, out, tc.msg)
				}
			}
			if n := len(a.d.inst.Load().Zones); n != 1 {
				t.Errorf("%d zones after a refused import, want 1", n)
			}
		})
	}
}

// TestCloudImportHotWater: the hot-water zone takes its program and no room setting.
func TestCloudImportHotWater(t *testing.T) {
	a := newInstallAPI(t)
	home := map[string]any{"zones": []map[string]any{{
		"id": 0, "name": "Hot Water", "type": "HOT_WATER",
		"blocks": []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "00:00", nil), cloudBlock("MONDAY_TO_SUNDAY", "06:00", 55)},
	}}}
	code, out := a.call(http.MethodPost, "/api/install/import", home)
	if code != http.StatusOK {
		t.Fatalf("import: %d %v", code, out)
	}
}

// TestCloudImportByNumber: the number selects the zone, also between two names that differ in case only.
func TestCloudImportByNumber(t *testing.T) {
	a := newInstallAPI(t)
	for n, name := range map[int]string{2: "Study", 5: "study"} {
		a.mutate(http.MethodPost, "/api/install/zones", map[string]any{"number": n, "name": name, "kind": "heating"})
	}
	home := map[string]any{"zones": []map[string]any{{"id": 7, "number": 5, "name": "Lounge", "type": "HEATING", "away_temperature_c": 15,
		"blocks": []map[string]any{cloudBlock("MONDAY_TO_SUNDAY", "00:00", 19)}}}}
	if code, out := a.call(http.MethodPost, "/api/install/import", home); code != http.StatusOK {
		t.Fatalf("import: %d %v", code, out)
	}
	in := a.d.inst.Load()
	if z, _ := in.ZoneByNumber(5); len(in.Zones) != 2 || z.Name != "study" || !reflect.DeepEqual(in.Options.AwayTemperatures, map[int]float64{5: 15}) {
		t.Errorf("zones = %+v, away = %v, want the settings on zone 5 alone", in.Zones, in.Options.AwayTemperatures)
	}
	if code, _ := a.call(http.MethodGet, "/api/zones/2/schedule", nil); code != http.StatusNotFound {
		t.Errorf("zone 2 has a schedule: %d", code)
	}
}
