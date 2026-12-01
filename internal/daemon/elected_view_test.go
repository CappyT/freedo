package daemon

import (
	"net/http"
	"testing"

	"freedo/tado"
)

// electedFixture is the fixture with zone 5 declaring no reporter (default
// election), zone 8 owned by the coordinator, and zone 1 and 2 declaring one.
func electedFixture(t *testing.T) *tado.Install {
	return windowInstall(t, func(in *tado.Install) {
		for i := range in.Zones {
			if in.Zones[i].Number == 5 || in.Zones[i].Number == 8 {
				in.Zones[i].Reporter = nil
			}
		}
		in.Options.ZoneOwners = map[int]string{8: tado.ZoneOwnerCoordinator}
	})
}

// TestZonesViewNamesTheElectedDevice: /api/zones tells which device is elected
// and whether the installation declared it or freedo chose it. `reporter` stays
// the declared one.
func TestZonesViewNamesTheElectedDevice(t *testing.T) {
	in := electedFixture(t)
	_, url := newWindowDaemon(t, in, newTestClock(windowStart), nil)
	var zones struct {
		Declared []struct {
			Number        int    `json:"number"`
			Reporter      string `json:"reporter"`
			Elected       string `json:"elected"`
			ElectedSource string `json:"electedSource"`
		} `json:"declared"`
	}
	if code := getJSON(t, url+"/api/zones", &zones); code != http.StatusOK {
		t.Fatalf("zones: code=%d", code)
	}
	want := map[int][3]string{
		1: {wireShort(t, in, "RU1000000001"), wireShort(t, in, "RU1000000001"), "declared"},
		5: {"", wireShort(t, in, "VA1000000001"), "default"},
		8: {"", "", ""},
		0: {"", "", ""},
	}
	for _, z := range zones.Declared {
		w, ok := want[z.Number]
		if !ok {
			continue
		}
		if z.Reporter != w[0] || z.Elected != w[1] || z.ElectedSource != w[2] {
			t.Errorf("zone %d: reporter=%q elected=%q electedSource=%q, want %q, %q, %q",
				z.Number, z.Reporter, z.Elected, z.ElectedSource, w[0], w[1], w[2])
		}
		delete(want, z.Number)
	}
	if len(want) != 0 {
		t.Errorf("zones not listed: %v", want)
	}
}

// TestInstallZonesViewNamesTheElectedDevice: the same for GET /api/install/zones,
// with wire EUIs and snake case.
func TestInstallZonesViewNamesTheElectedDevice(t *testing.T) {
	seed := electedFixture(t)
	a := newInstallAPIOn(t, seed)
	res := a.get("/api/install/zones")
	list, _ := res["zones"].([]any)
	got := map[int][2]any{}
	for _, v := range list {
		z := v.(map[string]any)
		got[int(z["number"].(float64))] = [2]any{z["elected"], z["elected_source"]}
	}
	eui := func(serial string) string {
		d, err := seed.Resolve(serial)
		if err != nil {
			t.Fatal(err)
		}
		return hexRef(d)
	}
	want := map[int][2]any{
		1: {eui("RU1000000001"), "declared"},
		5: {eui("VA1000000001"), "default"},
		8: {nil, nil},
		0: {nil, nil},
	}
	for n, w := range want {
		if got[n] != w {
			t.Errorf("zone %d: elected, elected_source = %v, want %v", n, got[n], w)
		}
	}
}
