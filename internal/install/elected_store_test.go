package install

import (
	"context"
	"path/filepath"
	"testing"

	"freedo/tado"
)

const electedStoreYAML = `
version: 1
home_id: 7654321
network_key: "000102030405060708090a0b0c0d0e0f"
coordinator:
  eui: "1000000000c51b00"
  serial: IB0000000001
devices:
  - {kind: thermostat, eui: "2000000000c51b00", serial: RU0000000001, label: hall}
  - {kind: valve, eui: "3000000000c51b00", serial: VA0000000001, label: first}
  - {kind: sensor, eui: "3200000000c51b00", serial: SU0000000001, label: probe}
circuits:
  - {id: 1, name: house, heat_source: RU0000000001}
zones:
  - {number: 1, name: z, kind: heating, circuit: 1, members: [VA0000000001]}
options:
  utc_offset_min: 60
`

func loadElectedStore(t *testing.T, in *tado.Install) *tado.Install {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.db")
	if err := WriteInstall(path, in); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, _, err := store.LoadInstall(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestReplaceInstallStoresOnlyWhatIsDeclared: a zone that declares no measuring
// device keeps none in the rows, so a sensor that joins later is elected by the
// default rule and not hidden behind a stored fallback.
func TestReplaceInstallStoresOnlyWhatIsDeclared(t *testing.T) {
	in, err := tado.Parse([]byte(electedStoreYAML))
	if err != nil {
		t.Fatal(err)
	}
	got := loadElectedStore(t, in)
	if z := got.Zones[0]; z.MeasuringDevice != "" || len(z.Reporter) != 0 {
		t.Fatalf("stored measuring_device = %q, reporter = %v, want none: nothing was declared", z.MeasuringDevice, z.Reporter)
	}
	got.Zones[0].Members = append(got.Zones[0].Members, "3200000000c51b00")
	if el, err := got.ElectedDevice(1); err != nil || el.Serial != "SU0000000001" {
		t.Errorf("elected after the sensor joined = %v, %v; want SU0000000001", el, err)
	}
}

// TestReplaceInstallKeepsADeclaredMeasuringDevice: a declared measuring device
// round-trips.
func TestReplaceInstallKeepsADeclaredMeasuringDevice(t *testing.T) {
	in, err := tado.Parse([]byte(electedStoreYAML))
	if err != nil {
		t.Fatal(err)
	}
	in.Zones[0].Members = append(in.Zones[0].Members, "SU0000000001")
	in.Zones[0].MeasuringDevice = "VA0000000001"
	got := loadElectedStore(t, in)
	if el, err := got.ElectedDevice(1); err != nil || el.Serial != "VA0000000001" {
		t.Errorf("elected = %v, %v; want the declared VA0000000001", el, err)
	}
}
