package daemon

// cloud_import: rooms, weekly programs and room settings of a tado cloud home.
// The client sends a snapshot without personal data. The Home Assistant integration
// reads the cloud itself, and the dashboard lets the daemon read it (cloud_login).
// Devices are not part of it. The cloud gives no radio key, so they pair from scratch, and a device
// that joins a room takes the program the room holds.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"freedo/tado"
)

// cloudSnapshot is the body of both import routes.
type cloudSnapshot struct {
	// Timezone is the IANA zone of the home. Empty leaves options.timezone.
	Timezone string      `json:"timezone"`
	Zones    []cloudZone `json:"zones"`
}

// cloudZone is one zone of the cloud home. A nil setting leaves what freedo holds.
type cloudZone struct {
	ID int `json:"id"`
	// Number is the declared zone that takes the room. Nil lets the name decide.
	Number           *int               `json:"number,omitempty"`
	Name             string             `json:"name"`
	Type             string             `json:"type"` // HEATING or HOT_WATER
	OpenWindow       *cloudOpenWindow   `json:"open_window,omitempty"`
	EarlyStart       *bool              `json:"early_start,omitempty"`
	DeviceOverlayEnd *cloudOverlayEnd   `json:"device_overlay_end,omitempty"`
	AwayTemperatureC *float64           `json:"away_temperature_c,omitempty"`
	Blocks           []cloudZoneProgram `json:"blocks"`
}

type cloudOpenWindow struct {
	Enabled     bool `json:"enabled"`
	DurationSec int  `json:"duration_sec"`
}

// cloudOverlayEnd is the termination condition the cloud gives a change made on
// a device: MANUAL, TADO_MODE or TIMER.
type cloudOverlayEnd struct {
	Type        string `json:"type"`
	DurationSec int    `json:"duration_sec"`
}

// cloudZoneProgram is one block of the active timetable. TemperatureC is nil in
// a block that is off.
type cloudZoneProgram struct {
	DayType      string   `json:"day_type"`
	Start        string   `json:"start"`
	TemperatureC *float64 `json:"temperature_c"`
}

// cloudDayMasks maps the day types of the three timetable kinds to the day mask.
var cloudDayMasks = map[string]byte{
	"MONDAY_TO_SUNDAY": 0x7f,
	"MONDAY_TO_FRIDAY": 0x1f,
	"MONDAY":           0x01,
	"TUESDAY":          0x02,
	"WEDNESDAY":        0x04,
	"THURSDAY":         0x08,
	"FRIDAY":           0x10,
	"SATURDAY":         0x20,
	"SUNDAY":           0x40,
}

// cloudImportZone is the plan for one zone.
type cloudImportZone struct {
	number   int
	create   bool
	kind     tado.ZoneKind
	name     string
	patch    zonePatch
	programs []tado.ScheduleProgram
	skipped  []string
	id       int
}

type cloudImportPlan struct {
	timezone string
	zones    []cloudImportZone
}

func (p cloudImportPlan) view() map[string]any {
	zones := make([]map[string]any, 0, len(p.zones))
	for _, z := range p.zones {
		settings := map[string]any{}
		if v := z.patch.OpenWindowDetection; v != nil {
			settings["open_window_detection"] = *v
		}
		if v := z.patch.OpenWindowDuration; v != nil {
			settings["open_window_duration_sec"] = *v
		}
		if v := z.patch.EarlyStart; v != nil {
			settings["early_start"] = *v
		}
		if v := z.patch.DeviceOverlayEnd; v != nil {
			settings["device_overlay_end"] = *v
		}
		if v := z.patch.DeviceOverlayEndSec; v != nil {
			settings["device_overlay_end_sec"] = *v
		}
		if v := z.patch.AwayTemperatureC.value; v != nil {
			settings["away_temperature_c"] = *v
		}
		zones = append(zones, map[string]any{
			"id": z.id, "number": z.number, "name": z.name, "kind": string(z.kind), "create": z.create,
			"settings": settings, "programs": programViews(z.programs), "skipped": warningList(z.skipped),
		})
	}
	var timezone any
	if p.timezone != "" {
		timezone = p.timezone
	}
	return map[string]any{"timezone": timezone, "zones": zones}
}

// planCloudImport checks the whole snapshot against the installation and returns
// what an import writes. A zone updates the declared one that it names by number, or
// else the one with its name and kind. Any other zone is new. The rules that only the
// store knows apply in ImportRooms.
func planCloudImport(in *tado.Install, s cloudSnapshot) (cloudImportPlan, error) {
	plan := cloudImportPlan{timezone: s.Timezone}
	if s.Timezone != "" {
		if _, err := tado.LoadTimezone(s.Timezone); err != nil {
			return plan, badf("timezone: %v", err)
		}
	}
	if len(s.Zones) == 0 {
		return plan, badf("zones is empty")
	}
	next, hotWater := 1, false
	for i := range in.Zones {
		next = max(next, in.Zones[i].Number+1)
		hotWater = hotWater || in.Zones[i].Kind == tado.ZoneHotWater
	}
	taken := map[int]string{}
	for i, c := range s.Zones {
		at := fmt.Sprintf("zones[%d]", i)
		z := cloudImportZone{id: c.ID, name: strings.TrimSpace(c.Name)}
		if z.name == "" {
			return plan, badf("%s.name is required", at)
		}
		switch c.Type {
		case "HEATING":
			z.kind = tado.ZoneHeating
		case "HOT_WATER":
			z.kind = tado.ZoneHotWater
		default:
			return plan, badf("%s.type %q is unknown: want HEATING or HOT_WATER", at, c.Type)
		}
		if c.Number != nil {
			d, err := in.ZoneByNumber(*c.Number)
			if err != nil || d.Kind != z.kind {
				return plan, badf("%s.number: no %s zone %d is declared", at, z.kind, *c.Number)
			}
			z.number = d.Number
		}
		for j := range in.Zones {
			d := &in.Zones[j]
			if z.number != 0 {
				break
			}
			if d.Kind == z.kind && (z.kind == tado.ZoneHotWater || strings.EqualFold(strings.TrimSpace(d.Name), z.name)) {
				z.number = d.Number
				break
			}
		}
		if z.number == 0 {
			if z.kind == tado.ZoneHotWater && hotWater {
				return plan, badf("%s: a home has one hot-water zone", at)
			}
			hotWater = hotWater || z.kind == tado.ZoneHotWater
			z.number, z.create = next, true
			next++
		}
		if other, dup := taken[z.number]; dup {
			return plan, badf("%s: %q and %q are the same zone %d", at, other, z.name, z.number)
		}
		taken[z.number] = z.name
		if err := z.settings(at, c); err != nil {
			return plan, err
		}
		programs, err := cloudPrograms(at, c.Blocks, z.kind)
		if err != nil {
			return plan, err
		}
		z.programs = programs
		if programs == nil {
			z.skipped = append(z.skipped, "schedule")
		}
		plan.zones = append(plan.zones, z)
	}
	return plan, nil
}

// settings maps the room settings. They belong to a heating zone only.
func (z *cloudImportZone) settings(at string, c cloudZone) error {
	if z.kind != tado.ZoneHeating {
		return nil
	}
	if w := c.OpenWindow; w != nil {
		z.patch.OpenWindowDetection = &w.Enabled
		if w.DurationSec != 0 {
			if w.DurationSec < 0 || w.DurationSec > 0xffff {
				return badf("%s.open_window.duration_sec must be within 1..65535", at)
			}
			z.patch.OpenWindowDuration = &w.DurationSec
		}
	}
	z.patch.EarlyStart = c.EarlyStart
	if o := c.DeviceOverlayEnd; o != nil {
		end := tado.OverlayEnd{}
		switch o.Type {
		case "MANUAL":
			end.Mode = tado.OverlayEndManual
		case "TADO_MODE":
			end.Mode = tado.OverlayEndUntilNext
		case "TIMER":
			end = tado.OverlayEnd{Mode: tado.OverlayEndTimer, DurationSec: o.DurationSec}
		default:
			return badf("%s.device_overlay_end.type %q is unknown: want MANUAL, TADO_MODE or TIMER", at, o.Type)
		}
		if msg := end.Check(); msg != "" {
			return badf("%s.device_overlay_end: %s", at, msg)
		}
		z.patch.DeviceOverlayEnd = &end.Mode
		if end.Mode == tado.OverlayEndTimer {
			z.patch.DeviceOverlayEndSec = &end.DurationSec
		}
	}
	if t := c.AwayTemperatureC; t != nil {
		if *t < zoneMinC || *t > zoneMaxC {
			return badf("%s.away_temperature_c must be within %g..%g C", at, float64(zoneMinC), float64(zoneMaxC))
		}
		z.patch.AwayTemperatureC = optFloat{set: true, value: t}
	}
	return nil
}

// cloudPrograms maps the blocks of a timetable to the day programs of a zone, nil
// without a block. A block that is off becomes a disabled entry.
func cloudPrograms(at string, blocks []cloudZoneProgram, kind tado.ZoneKind) ([]tado.ScheduleProgram, error) {
	if len(blocks) == 0 {
		return nil, nil
	}
	offC := zoneMinC
	if kind == tado.ZoneHotWater {
		offC = tado.DHWMinC
	}
	var out []tado.ScheduleProgram
	for i, b := range blocks {
		at := fmt.Sprintf("%s.blocks[%d]", at, i)
		mask, ok := cloudDayMasks[b.DayType]
		if !ok {
			return nil, badf("%s.day_type %q is unknown", at, b.DayType)
		}
		start, err := time.Parse("15:04", b.Start)
		if err != nil {
			return nil, badf("%s.start %q is not a time as 07:30", at, b.Start)
		}
		entry := tado.ScheduleEntry{Minute: start.Hour()*60 + start.Minute(), SetpointCenti: int(offC * 100)}
		if b.TemperatureC != nil {
			centi, err := centiDegrees(*b.TemperatureC)
			if err != nil {
				return nil, badf("%s.temperature_c must have at most two decimal places", at)
			}
			entry.SetpointCenti, entry.Enabled = centi, true
		}
		j := slices.IndexFunc(out, func(p tado.ScheduleProgram) bool { return p.DayMask == mask })
		if j < 0 {
			out = append(out, tado.ScheduleProgram{DayMask: mask})
			j = len(out) - 1
		}
		out[j].Entries = append(out[j].Entries, entry)
	}
	for i := range out {
		slices.SortFunc(out[i].Entries, func(a, b tado.ScheduleEntry) int { return a.Minute - b.Minute })
	}
	slices.SortFunc(out, func(a, b tado.ScheduleProgram) int { return int(a.DayMask&-a.DayMask) - int(b.DayMask&-b.DayMask) })
	var err error
	if kind == tado.ZoneHotWater {
		err = validateHotWaterSchedule(out)
	} else if err = tado.ValidateSchedule(out); err == nil {
		err = validateScheduleRange(out, zoneMinC, zoneMaxC, "")
	}
	if err != nil {
		return nil, badf("%s.blocks: %v", at, err)
	}
	return out, nil
}

// postCloudImportPreview answers what the import of the snapshot would write. It makes
// the transaction of the import and drops it, so it refuses what the import refuses.
func (d *daemon) postCloudImportPreview(w http.ResponseWriter, r *http.Request) {
	d.cloudImport(w, r, true)
}

// postCloudImport writes the rooms, their settings and the home programs of the active
// preset in one transaction, and the engine takes them over after it.
func (d *daemon) postCloudImport(w http.ResponseWriter, r *http.Request) {
	d.cloudImport(w, r, false)
}

func (d *daemon) cloudImport(w http.ResponseWriter, r *http.Request, try bool) {
	var s cloudSnapshot
	if !decodeBody(w, r, &s) {
		return
	}
	store, ok := d.installStore(w)
	if !ok {
		return
	}
	d.installMu.Lock()
	defer d.installMu.Unlock()
	in := d.inst.Load()
	if in == nil {
		writeResolveErr(w, errNoInstall)
		return
	}
	plan, err := planCloudImport(in, s)
	if err != nil {
		writeInstallErr(w, err)
		return
	}
	preset, err := d.doReq(r, func(*tado.EmuState) (any, error) {
		d.ensurePresets()
		return d.activePreset, nil
	})
	if writeAPIErr(w, err) {
		return
	}
	res, err := store.ImportRooms(r.Context(), plan, preset.(int64), try)
	if err != nil {
		writeInstallErr(w, err)
		return
	}
	view := plan.view()
	view["rev"] = res.Rev
	if try {
		writeJSON(w, http.StatusOK, view)
		return
	}
	if err := d.applyInstall(res.Install); err != nil {
		writeInstallErr(w, err)
		return
	}
	// The rooms are written, so a client that went away does not stop this.
	_, err = d.do(func(e *tado.EmuState) (any, error) {
		if d.presets[preset.(int64)] == nil {
			return nil, nil // deleted since the transaction, with its programs
		}
		for _, z := range plan.zones {
			if z.programs == nil {
				continue
			}
			if err := d.serveZoneProgram(e, preset.(int64), z.number, false, z.programs, z.kind == tado.ZoneHeating); err != nil {
				return nil, fmt.Errorf("zone %d schedule: %w", z.number, err)
			}
		}
		return nil, nil
	})
	if writeAPIErr(w, d.persist(err)) {
		return
	}
	view["warnings"] = warningList(res.Warnings)
	writeJSON(w, http.StatusOK, view)
}

// ImportRooms writes the whole plan or nothing. With try it makes the checks alone.
func (s *stateStore) ImportRooms(ctx context.Context, plan cloudImportPlan, preset int64, try bool) (installResult, error) {
	return s.mutateOrTry(ctx, nil, try, func(ctx context.Context, tx querier, cur *tado.Install) error {
		for _, z := range plan.zones {
			if z.create {
				if err := createZone(ctx, tx, zoneCreate{Number: &z.number, Name: z.name, Kind: string(z.kind)}); err != nil {
					return err
				}
			}
			if err := patchZone(ctx, tx, cur, z.number, z.patch); err != nil {
				return err
			}
			if z.programs != nil {
				if err := writeZoneProgram(ctx, tx, preset, z.number, false, z.programs); err != nil {
					return err
				}
			}
		}
		if plan.timezone == "" {
			return nil
		}
		return setInstallValue(ctx, tx, "timezone", plan.timezone)
	})
}
