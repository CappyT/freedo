package daemon

import (
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"testing"

	"freedo/tado"
)

func moduleRoute(ref string) string {
	return "/api/install/devices/" + ref + "/interface_module"
}

// moduleIssues reads the health list of refused and suspicious ids on the
// engine goroutine.
func (a *installAPI) moduleIssues() []tado.InterfaceModuleIssue {
	a.t.Helper()
	v, err := a.d.do(func(e *tado.EmuState) (any, error) { return e.InterfaceModuleIssues(), nil })
	if err != nil {
		a.t.Fatal(err)
	}
	return v.([]tado.InterfaceModuleIssue)
}

func (a *installAPI) thermostatKey() string {
	a.t.Helper()
	dev, err := a.d.inst.Load().Resolve(apiThermostatEUI)
	if err != nil {
		a.t.Fatal(err)
	}
	return hex.EncodeToString(dev.WireEUI())
}

func TestInterfaceModuleRouteSetsAndPersistsTheID(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()

	code, res := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": 80})
	if code != http.StatusOK || res["module"] != float64(80) || res["family"] != "ebus_a" || res["source"] != "operator" {
		t.Fatalf("PUT = %d %v, want 200 with module 80, ebus_a, operator", code, res)
	}
	v, err := a.d.do(func(e *tado.EmuState) (any, error) { return e.UnknownInterfaceModules(), nil })
	if err != nil || len(v.([]string)) != 0 {
		t.Errorf("unknown modules after the PUT = %v (%v), want none", v, err)
	}

	stored, err := a.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.InterfaceModule[a.thermostatKey()]; got != 80 {
		t.Fatalf("stored interface module = %d, want 80 saved by the PUT", got)
	}
	restarted := bootEmuFromStore(t, a.store)
	if got := restarted.UnknownInterfaceModules(); len(got) != 0 {
		t.Errorf("unknown modules after the restart = %v, want none", got)
	}
	dev, err := a.d.inst.Load().Resolve(apiThermostatEUI)
	if err != nil {
		t.Fatal(err)
	}
	if st := restarted.InterfaceModuleState(dev); st.Module == nil || *st.Module != 80 {
		t.Errorf("state after the restart = %+v, want module 80", st)
	}
	var served []string
	for _, tlv := range tado.ParseTLVs(restarted.ExportDesiredState().Config[a.thermostatKey()].Body) {
		if tlv.Tag == "015d" {
			served = append(served, hex.EncodeToString(tlv.Val))
		}
	}
	if len(served) != 1 || served[0] != "0050" {
		t.Errorf("served 015d after the restart = %v, want 0050 alone", served)
	}
}

func TestInterfaceModuleRouteRefusals(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	for _, tc := range []struct {
		name, ref, body string
		want            int
		message         string
	}{
		{"a valve", apiValveEUI, `{"module": 80}`, http.StatusBadRequest, "wall thermostat"},
		{"an unknown ref", "ffffffffffffffff", `{"module": 80}`, http.StatusNotFound, ""},
		{"the firmware default", apiThermostatEUI, `{"module": 0}`, http.StatusBadRequest, "firmware default"},
		{"the valve id", apiThermostatEUI, `{"module": 112}`, http.StatusBadRequest, "valve"},
		{"the teardown value", apiThermostatEUI, `{"module": 32767}`, http.StatusBadRequest, "tears"},
		{"an id no image answers", apiThermostatEUI, `{"module": 999}`, http.StatusBadRequest, "no known wall thermostat image"},
		{"a value above 16 bits", apiThermostatEUI, `{"module": 70000}`, http.StatusBadRequest, "0 to 65535"},
		{"the stub image", apiThermostatEUI, `{"module": 202}`, http.StatusBadRequest, "no boiler bus"},
		{"the no module id", apiThermostatEUI, `{"module": 200}`, http.StatusBadRequest, "no boiler bus"},
		{"a current above 16 bits", apiThermostatEUI, `{"module": 80, "current": 70000}`, http.StatusBadRequest, "current"},
		{"a negative value", apiThermostatEUI, `{"module": -1}`, http.StatusBadRequest, "0 to 65535"},
		{"no module", apiThermostatEUI, `{}`, http.StatusBadRequest, "module is required"},
		{"an unknown field", apiThermostatEUI, `{"module": 80, "force": true}`, http.StatusBadRequest, "force"},
	} {
		code, res := a.raw(http.MethodPut, moduleRoute(tc.ref), tc.body)
		if code != tc.want || !strings.Contains(res["error"].(string), tc.message) {
			t.Errorf("%s: PUT = %d %v, want %d naming %q", tc.name, code, res, tc.want, tc.message)
		}
	}
	code, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil)
	if code != http.StatusOK || res["module"] != nil || res["source"] != nil {
		t.Errorf("GET after the refusals = %d %v, want no id held", code, res)
	}
	if code, _ := a.call(http.MethodGet, moduleRoute(apiValveEUI), nil); code != http.StatusBadRequest {
		t.Errorf("GET on a valve = %d, want 400", code)
	}
}

func TestInterfaceModuleRouteGETListsTheAcceptedIDs(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	code, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil)
	if code != http.StatusOK || res["module"] != nil || res["family"] != "unknown" || res["source"] != nil {
		t.Fatalf("GET before = %d %v, want no id and family unknown", code, res)
	}
	known, _ := res["known"].([]any)
	ids := make([]int, 0, len(known))
	var held any
	for _, item := range known {
		entry := item.(map[string]any)
		id := int(entry["module"].(float64))
		ids = append(ids, id)
		if entry["family"] != tado.InterfaceModuleFamily(uint16(id)) {
			t.Errorf("known %d has family %v", id, entry["family"])
		}
		// Every listed id must pass the PUT.
		if code, body := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": id, "current": held}); code != http.StatusOK {
			t.Errorf("PUT of the listed id %d = %d %v", id, code, body)
		}
		held = id
	}
	if !sort.IntsAreSorted(ids) || len(ids) < 10 {
		t.Errorf("known ids = %v, want a sorted list of the table", ids)
	}
	for _, id := range ids {
		if id == 202 || id == 200 || id == 0 {
			t.Errorf("known ids hold %d, which the route does not offer", id)
		}
	}

	if code, _ := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": 71, "current": held}); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}
	_, res = a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil)
	if res["module"] != float64(71) || res["family"] != "opentherm" || res["source"] != "operator" {
		t.Errorf("GET after = %v, want 71, opentherm, operator", res)
	}
}

func TestOperatorModuleOutranksAReportAndQueuesTheRereadAgain(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	if code, _ := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": 71}); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}
	if issues := a.moduleIssues(); len(issues) != 0 {
		t.Fatalf("issues after the PUT = %+v, want none", issues)
	}

	// The thermostat took the document and its re-read trigger left the queue.
	key := a.thermostatKey()
	if _, err := a.d.do(func(e *tado.EmuState) (any, error) { e.DropQueue(key); return nil, nil }); err != nil {
		t.Fatal(err)
	}

	a.reportThermostatModule(80)
	_, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil)
	if res["module"] != float64(71) || res["source"] != "operator" {
		t.Errorf("GET after the report = %v, want 71 from operator", res)
	}
	issues := a.moduleIssues()
	if len(issues) != 1 || issues[0].Module != 80 || issues[0].Refused || !strings.Contains(issues[0].Reason, "holds 71 (operator)") {
		t.Errorf("issues = %+v, want one warning that freedo holds the operator id 71", issues)
	}
	// The daemon may already have sent the trigger: it is in the queue until the thermostat answers.
	v, err := a.d.do(func(e *tado.EmuState) (any, error) { return e.Pending(key), nil })
	if err != nil || v != 1 {
		t.Errorf("downlinks queued after the report = %v (%v), want the one re-read trigger", v, err)
	}
	stored, err := a.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.InterfaceModule[key]; got != 71 {
		t.Errorf("stored id = %d after the report, want 71", got)
	}
}

func TestReportedModuleStaysAgainstAnotherReport(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	a.reportThermostatModule(71)
	a.reportThermostatModule(80)
	if _, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil); res["module"] != float64(71) {
		t.Errorf("held after a report of another id = %v, want 71: a report teaches only while no id is held", res["module"])
	}
	if issues := a.moduleIssues(); len(issues) != 1 || issues[0].Module != 80 {
		t.Errorf("issues = %+v, want one warning for 80", issues)
	}
}

func TestOperatorModuleSameAsTheReportRaisesNoWarning(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	if code, _ := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": 71}); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}
	a.reportThermostatModule(71)
	if issues := a.moduleIssues(); len(issues) != 0 {
		t.Errorf("issues = %+v, want none for a report that agrees", issues)
	}
	_, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil)
	if res["source"] != "operator" {
		t.Errorf("source = %v, want operator: the report confirms the id", res["source"])
	}
}

// A plant without a boiler connection clears a wrong id with a module of null.
// The clear survives a restart, and a body without module never clears.
func TestInterfaceModuleRouteClearsTheIDWithoutABoiler(t *testing.T) {
	a := newInstallAPI(t)
	a.declareDevices()
	a.mutate(http.MethodPost, "/api/install/zones", map[string]any{"number": 1, "name": "lounge", "kind": "heating"})
	a.mutate(http.MethodPut, "/api/install/zones/1/members", map[string]any{"members": []string{"RU9000000001", "VA9000000001"}})
	if code, res := a.call(http.MethodPut, moduleRoute(apiThermostatEUI), map[string]any{"module": 1}); code != http.StatusOK {
		t.Fatalf("PUT of 1 = %d %v", code, res)
	}

	if code, res := a.raw(http.MethodPut, moduleRoute(apiThermostatEUI), `{"module": null, "current": 1}`); code != http.StatusBadRequest ||
		!strings.Contains(res["error"].(string), "no_boiler") {
		t.Errorf("clear with a boiler = %d %v, want 400 naming no_boiler", code, res)
	}
	a.mutate(http.MethodPut, "/api/install/boiler", map[string]any{"no_boiler": true})
	if code, res := a.raw(http.MethodPut, moduleRoute(apiThermostatEUI), `{"current": 1}`); code != http.StatusBadRequest ||
		!strings.Contains(res["error"].(string), "module is required") {
		t.Errorf("PUT without module = %d %v, want 400", code, res)
	}
	if code, _ := a.raw(http.MethodPut, moduleRoute(apiThermostatEUI), `{"module": null}`); code != http.StatusConflict {
		t.Errorf("clear without current = %d, want 409: the thermostat holds 1", code)
	}
	code, res := a.raw(http.MethodPut, moduleRoute(apiThermostatEUI), `{"module": null, "current": 1}`)
	if code != http.StatusOK || res["module"] != nil || res["cleared"] != true || res["source"] != "operator" {
		t.Fatalf("clear = %d %v, want 200, no module, cleared by the operator", code, res)
	}
	if code, res := a.call(http.MethodGet, moduleRoute(apiThermostatEUI), nil); code != http.StatusOK || res["cleared"] != true {
		t.Errorf("GET = %d %v, want cleared", code, res)
	}

	stored, err := a.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := stored.InterfaceModule[a.thermostatKey()]; !ok || v != 0 {
		t.Fatalf("stored id = %d (%t), want the cleared mark 0", v, ok)
	}
	dev, err := a.d.inst.Load().Resolve(apiThermostatEUI)
	if err != nil {
		t.Fatal(err)
	}
	if st := bootEmuFromStore(t, a.store).InterfaceModuleState(dev); !st.Cleared || st.Module != nil {
		t.Errorf("state after the restart = %+v, want cleared", st)
	}
}
