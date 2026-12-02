package daemon

import (
	"context"
	"encoding/hex"
	"fmt"
	"log"
	"slices"
	"time"

	"freedo/tado"
)

// alertHeatDemandLost is raised on a device that lost the observe subscription
// of an owned zone for heatDemandLostAfter: the boiler does not follow that
// zone. The alert entry carries zones, the sorted zone numbers.
const alertHeatDemandLost = "heatDemandLost"

const (
	// heatDemandLostAfter is the Max-Age of a notification (1800 s), the time
	// to retransmit it (15 s) and a margin. A subscription of the thermostat
	// that lapsed in that time has been refreshed by a new registration, or is
	// gone.
	heatDemandLostAfter = 35 * time.Minute
	// rebootRepairEvery is the shortest time between two automatic reboots of
	// a device.
	rebootRepairEvery = 2 * time.Hour
)

// lostDemand is a device that holds lost observers for long enough to alert.
type lostDemand struct {
	dev   *tado.Device
	zones []int
	// since is the start of the lost time of each zone: the later of the
	// lost mark and the start of the daemon.
	since map[int]time.Time
}

// lostDemands lists, by device ref, the devices that have an observer of an
// owned zone lost for heatDemandLostAfter or more. The lost time counts from
// the later of the lost mark and the start of the daemon: a restart gives the
// thermostat the time to register again.
func (d *daemon) lostDemands(e *tado.EmuState, inst *tado.Install, now time.Time) map[string]*lostDemand {
	out := map[string]*lostDemand{}
	for i := range inst.Zones {
		z := &inst.Zones[i]
		if z.Kind != tado.ZoneHeating {
			continue
		}
		for _, o := range e.ZoneObservers(z.Number) {
			if !o.Lost {
				continue
			}
			since := o.LostSince
			if d.started.After(since) {
				since = d.started
			}
			if now.Sub(since) < heatDemandLostAfter {
				continue
			}
			dev, err := inst.Resolve(o.Target)
			if err != nil {
				continue
			}
			x := out[dev.Ref()]
			if x == nil {
				x = &lostDemand{dev: dev, since: map[int]time.Time{}}
				out[dev.Ref()] = x
			}
			x.zones = append(x.zones, z.Number)
			x.since[z.Number] = since
		}
	}
	for _, x := range out {
		slices.Sort(x.zones)
	}
	return out
}

// tickHeatDemand logs each lost observer once, and reboots a wall thermostat
// that holds one. The reboot is the only repair known: a thermostat that has
// lost its registrations and does not take new ones registers them again after
// a reboot (static analysis of the firmware, see docs/PROTOCOL.md).
func (d *daemon) tickHeatDemand(e *tado.EmuState) {
	inst := d.inst.Load()
	if inst == nil {
		return
	}
	now := d.retryNow()
	lost := d.lostDemands(e, inst, now)

	logged := map[string]time.Time{}
	blocked := map[string]string{}
	for ref, x := range lost {
		label := deviceLabel(x.dev)
		for _, zone := range x.zones {
			key := fmt.Sprintf("%s/%d", ref, zone)
			since := x.since[zone]
			logged[key] = since
			if d.heatDemandLogged[key].Equal(since) {
				continue
			}
			log.Printf("warning: zone %d: %s has not observed the zone for %d min: the boiler does not follow this zone",
				zone, label, int(heatDemandLostAfter/time.Minute))
		}
		if why := d.repairBlock(e, x.dev); why != "" {
			blocked[ref] = why
			if d.heatDemandBlocked[ref] != why {
				log.Printf("warning: %s holds lost zone observations and is not rebooted: %s", label, why)
			}
			continue
		}
		target := hex.EncodeToString(x.dev.WireEUI())
		if at, ok := d.heatDemandRebootAt[target]; ok && now.Sub(at) < rebootRepairEvery {
			continue
		}
		if slices.ContainsFunc(e.Queue(target), func(q tado.QueueEntry) bool { return q.Kind == "reboot" }) {
			continue
		}
		if err := d.rebootForObservers(e, inst, x.dev, target); err != nil {
			why := "the reboot is not queued: " + err.Error()
			blocked[ref] = why
			if d.heatDemandBlocked[ref] != why {
				log.Printf("warning: %s holds lost zone observations and is not rebooted: %s", label, why)
			}
			continue
		}
		if d.heatDemandRebootAt == nil {
			d.heatDemandRebootAt = map[string]time.Time{}
		}
		d.heatDemandRebootAt[target] = now
		d.saveObserverReboots(now)
		log.Printf("warning: rebooting %s to restore its zone observations", label)
	}
	d.heatDemandLogged, d.heatDemandBlocked = logged, blocked
}

// repairBlock names what stops the reboot of dev, or returns "".
func (d *daemon) repairBlock(e *tado.EmuState, dev *tado.Device) string {
	switch {
	case dev.Kind != tado.KindThermostat:
		return "only a wall thermostat is rebooted"
	case !d.txArmed() || e.BridgeSeen():
		return "transmit is not allowed"
	case !e.AutoQueueEnabled():
		return "automatic writes are off (no-auto-queue)"
	case d.deviceOffline(e, dev):
		return "the device is offline"
	}
	return ""
}

// rebootForObservers queues the reboot as POST /api/nodes/{id}/reboot does with an empty body.
func (d *daemon) rebootForObservers(e *tado.EmuState, inst *tado.Install, dev *tado.Device, target string) error {
	id, err := resolveID(e, inst, dev.Short(), nil)
	if err != nil {
		return err
	}
	if err := e.EnqueueReboot(target, id); err != nil {
		return err
	}
	d.dispatchQueued(e, target)
	d.saveEngineState(context.Background(), e, "reboot for the zone observers")
	return nil
}

// saveObserverReboots stores the time of the last automatic reboot of each
// device (meta observer_reboots), so a restart of the daemon keeps
// rebootRepairEvery. A time that is rebootRepairEvery old limits nothing and is
// dropped.
func (d *daemon) saveObserverReboots(now time.Time) {
	if d.state == nil {
		return
	}
	stored := map[string]int64{}
	for target, at := range d.heatDemandRebootAt {
		if now.Sub(at) < rebootRepairEvery {
			stored[target] = at.UnixMilli()
		}
	}
	if err := d.state.SetObserverReboots(context.Background(), stored); err != nil {
		log.Printf("persist the observer reboots: %v", err)
	}
}

// restoreObserverReboots loads the stored reboot times before the engine
// starts.
func (d *daemon) restoreObserverReboots() error {
	if d.state == nil {
		return nil
	}
	stored, err := d.state.ObserverReboots(context.Background())
	if err != nil {
		return err
	}
	d.heatDemandRebootAt = map[string]time.Time{}
	for target, ms := range stored {
		d.heatDemandRebootAt[target] = time.UnixMilli(ms).UTC()
	}
	return nil
}

// deviceLabel is the name of dev in the log: the label, else the serial, else
// the short address.
func deviceLabel(dev *tado.Device) string {
	switch {
	case dev.Label != "":
		return dev.Label
	case dev.Serial != "":
		return dev.Serial
	}
	return dev.Short()
}
