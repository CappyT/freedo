package tado

import (
	"encoding/binary"
	"errors"
	"slices"
	"sort"
	"strconv"
	"time"
)

const (
	interfaceModuleTag = "015d"
	// valveInterfaceModule is the tag 015d every valve holds. Any other value
	// leaves the valve without its controller after the next restart.
	valveInterfaceModule uint16 = 112
	// interfaceModuleTeardown is the 015d value on which the device tears its
	// controller down.
	interfaceModuleTeardown uint16 = 0x7fff
	// stubModule selects the STM32 image that drives no boiler bus.
	stubModule uint16 = 202
	// noModule starts no STM32 bus driver: the eBUS A image with null
	// functions. On the nRF52 it drives the relay into its heat demand state
	// five times at start, then never again.
	noModule uint16 = 200
	// clearedModule is the stored id of a thermostat whose id the operator
	// cleared. freedo refuses 0 as an id, so the value names nothing else, and
	// an older freedo drops it at restore.
	clearedModule uint16 = 0
	familyUnknown        = "unknown"
	// sourceOperator marks an id that the operator set through the API.
	sourceOperator = "operator"
	// sourceStored marks an id restored from the database: its origin is not kept.
	sourceStored = "stored"
)

// moduleFamily maps the interface module ids of the nRF52 registry (0x59fb4)
// to the boiler bus family each one drives. "relay" ids start the nRF52 relay
// module and no STM32 bus driver. "none" ids start no module at all: the STM32
// image holds a record with null functions.
var moduleFamily = map[uint16]string{
	71: "opentherm",
	0:  "none", 200: "none",
	1: "relay", 5: "relay", 6: "relay", 7: "relay", 9: "relay",
	80: "ebus_a", 83: "ebus_a",
	121: "ebus_b",
	4:   "ebus_c", 122: "ebus_c",
	20: "km", 22: "km", 23: "km", 24: "km", 50: "km",
	41: "ht_bus", 43: "ht_bus", 44: "ht_bus",
	120: "ems",
	100: "bsb", 110: "bsb", 111: "bsb", 123: "bsb",
	31: "scom", 32: "scom",
	3: "analog", 10: "analog", 11: "analog", 12: "analog", 30: "analog",
	40: "analog", 42: "analog", 60: "analog", 61: "analog",
	stubModule: "stub",
}

// InterfaceModuleFamily names the boiler bus family an interface module id
// selects, "unknown" for an id no overlay answers.
func InterfaceModuleFamily(v uint16) string {
	if f, ok := moduleFamily[v]; ok {
		return f
	}
	return familyUnknown
}

// KnownInterfaceModule is an interface module id an operator may set, with the
// boiler bus family it drives.
type KnownInterfaceModule struct {
	Module uint16 `json:"module"`
	Family string `json:"family"`
}

// KnownInterfaceModules lists, by id, the ids that SetInterfaceModule accepts.
// The ids that start no boiler bus are left out.
func KnownInterfaceModules() []KnownInterfaceModule {
	out := make([]KnownInterfaceModule, 0, len(moduleFamily))
	for v, family := range moduleFamily {
		if !drivesNoBus(v) && validThermostatModule(v) == nil {
			out = append(out, KnownInterfaceModule{Module: v, Family: family})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Module < out[j].Module })
	return out
}

// drivesNoBus reports the ids that start no boiler bus driver. The operator
// cannot set them: the call exists to restore a bus. A report of one is learned
// with a warning.
func drivesNoBus(v uint16) bool {
	return v == stubModule || v == noModule
}

// relayModule reports the eBus A ids that also drive the nRF relay.
func relayModule(v uint16) bool {
	switch v {
	case 1, 5, 6, 7, 9:
		return true
	}
	return false
}

// InterfaceModuleIssue is a wall thermostat whose reported interface module id
// was refused, or learned with a warning.
type InterfaceModuleIssue struct {
	Device  string `json:"device"`
	Module  uint16 `json:"module"`
	Family  string `json:"family"`
	Refused bool   `json:"refused"`
	Reason  string `json:"reason"`
}

// validInterfaceModule rejects the 015d values no device may be given. The
// device reads 0 as its own default, which on the wall thermostat is a different
// STM32 image.
func validInterfaceModule(v uint16) error {
	switch v {
	case 0:
		return errors.New("tado: interface module id 0 selects the firmware default image, not a module")
	case interfaceModuleTeardown:
		return errors.New("tado: interface module id 0x7fff tears the device's controller down")
	}
	return nil
}

// validThermostatModule is validInterfaceModule for the wall thermostat. 112 is
// the valve's module: no thermostat STM32 image matches it, and serving it stops
// the boiler interface.
func validThermostatModule(v uint16) error {
	if err := validInterfaceModule(v); err != nil {
		return err
	}
	if v == valveInterfaceModule {
		return errors.New("tado: interface module id 112 is the valve's, no wall thermostat image matches it")
	}
	if _, ok := moduleFamily[v]; !ok {
		return errors.New("tado: interface module id " + strconv.Itoa(int(v)) + " selects no known wall thermostat image")
	}
	return nil
}

// thermostatModule returns the interface module id of a declared wall
// thermostat. An id the thermostat never reported is looked up in the d/config
// document cached for it. With neither, the thermostat has no document to be
// served, so the cached one is dropped.
func (e *EmuState) thermostatModule(dev *Device) (uint16, bool) {
	key := hexEUI(dev.WireEUI())
	if v, ok := e.moduleID[key]; ok {
		return v, true
	}
	if v, ok := tlvU16(parseTLVList(e.cfgDoc[key].body), interfaceModuleTag); ok {
		if e.learnModuleID(dev, v, "cached d/config") {
			return v, true
		}
	}
	delete(e.cfgDoc, key)
	return 0, false
}

// noteConfigWithheld logs, once per device until a thermostat's module id is
// learned, a d/config GET answered without the held document: what names the
// answer.
func (e *EmuState) noteConfigWithheld(dst []byte, srcLbl, what string) {
	key := hexEUI(dst)
	if e.withheldLogged[key] {
		return
	}
	e.withheldLogged[key] = true
	e.log.Log("Data", srcLbl, "self", rsnConfigWithheld+"="+what, "")
}

// learnModuleID records the interface module id of a wall thermostat. It
// reports whether the value is held: one no thermostat may carry is refused.
// A report teaches freedo an id only while it holds none. A report of another
// id means the thermostat has not applied the id freedo serves yet, or the id
// was set by another coordinator: freedo keeps its id, warns, and queues the
// re-read again. The stub image, and a relay id after another family, are held
// with a warning.
func (e *EmuState) learnModuleID(dev *Device, v uint16, source string) bool {
	key := hexEUI(dev.WireEUI())
	if e.moduleCleared[key] && source != sourceOperator {
		e.log.Log("Config", dev.Ref(), "", rsnModuleWarning+"="+strconv.Itoa(int(v))+" from "+source+
			": the operator cleared the id, freedo serves the document without it again", "")
		e.rereadThermostat(dev, false)
		return false
	}
	if err := validThermostatModule(v); err != nil {
		e.flagModule(dev, v, true, err.Error())
		e.log.Log("Config", dev.Ref(), "", rsnModuleRefused+"="+strconv.Itoa(int(v))+" from "+source, "")
		return false
	}
	old, known := e.moduleID[key]
	if known && old != v && source != sourceOperator {
		e.flagModule(dev, v, false, "the thermostat reported "+strconv.Itoa(int(v))+", freedo holds "+
			strconv.Itoa(int(old))+" ("+e.moduleSource[key]+") and serves it again")
		e.rereadThermostat(dev, false)
		return false
	}
	switch issue, flagged := e.moduleIssue[key]; {
	case drivesNoBus(v):
		e.flagModule(dev, v, false, "the id "+strconv.Itoa(int(v))+" ("+InterfaceModuleFamily(v)+") drives no boiler bus")
	case relayModule(v) && known && InterfaceModuleFamily(old) != InterfaceModuleFamily(v):
		e.flagModule(dev, v, false, "the id drives the relay, the thermostat held "+
			InterfaceModuleFamily(old)+" ("+strconv.Itoa(int(old))+") before")
	case flagged && (issue.Refused || issue.Module != v):
		delete(e.moduleIssue, key)
	}
	if known && old == v {
		// A report of the held id leaves its source; the operator takes it over.
		if source == sourceOperator {
			e.moduleSource[key] = source
		}
		return true
	}
	e.moduleSource[key] = source
	e.moduleID[key] = v
	e.moduleLearned = true
	delete(e.withheldLogged, key)
	e.log.Log("Config", dev.Ref(), "", rsnModuleLearned+"="+strconv.Itoa(int(v))+" from "+source, "")
	return true
}

// moduleRereadEvery is the shortest time between two forced re-read triggers
// of one thermostat. A thermostat whose store already matches the served ETag
// answers every trigger with 2.03, so a report of another id would repeat the
// exchange at every report.
const moduleRereadEvery = 10 * time.Minute

// rereadThermostat rebuilds the document served to a wall thermostat and makes
// sure one re-read trigger waits in its queue, also when the document did not
// change: the thermostat reported an id other than the one in it. Without force
// it queues at most one trigger in moduleRereadEvery.
func (e *EmuState) rereadThermostat(dev *Device, force bool) {
	e.refreshThermostatDocument(dev)
	key := hexEUI(dev.WireEUI())
	if _, held := e.cfgDoc[key]; !held || e.ConfigRereadQueued(key) {
		return
	}
	now := e.cfg.Now()
	if last, ok := e.rereadAt[key]; ok && !force && now.Sub(last) < moduleRereadEvery {
		return
	}
	if err := e.queueConfigReread(key); err != nil {
		e.log.Log("Config", dev.Ref(), "", rsnBuildFail+" d/config reread "+err.Error(), "")
		return
	}
	e.rereadAt[key] = now
}

// InterfaceModuleHeldError says that a thermostat holds an id other than the
// one the caller expected, so the write changed nothing.
type InterfaceModuleHeldError struct {
	Module *uint16
	Source string
}

func (e *InterfaceModuleHeldError) Error() string {
	if e.Module == nil {
		return "tado: the thermostat holds no interface module id: send no current"
	}
	return "tado: the thermostat holds interface module id " + strconv.Itoa(int(*e.Module)) +
		" (source " + e.Source + "): send it as current to replace it"
}

// SetInterfaceModule stores the interface module id an operator gives a
// declared wall thermostat and rebuilds the document served to it. A
// thermostat that holds an id takes the new one only when current names the
// held id: the id may be one the thermostat reported itself. The ids 202 (stub)
// and 200 drive no boiler bus, and this call exists to restore one: it refuses
// them. This
// call is the only way to change a held id: a report never does.
func (e *EmuState) SetInterfaceModule(dev *Device, v uint16, current *uint16) error {
	if dev.Kind != KindThermostat {
		return errors.New("tado: only a wall thermostat has an interface module id")
	}
	if err := validThermostatModule(v); err != nil {
		return err
	}
	if drivesNoBus(v) {
		return errors.New("tado: interface module id " + strconv.Itoa(int(v)) + " starts no boiler bus")
	}
	if err := e.checkHeldModule(dev, current); err != nil {
		return err
	}
	delete(e.moduleCleared, hexEUI(dev.WireEUI()))
	e.learnModuleID(dev, v, sourceOperator)
	e.refreshThermostatDocument(dev)
	return nil
}

// checkHeldModule refuses a write whose current does not name the id the
// thermostat holds: nil for none.
func (e *EmuState) checkHeldModule(dev *Device, current *uint16) error {
	held := e.InterfaceModuleState(dev)
	if (held.Module == nil) != (current == nil) || (held.Module != nil && *held.Module != *current) {
		return &InterfaceModuleHeldError{Module: held.Module, Source: deref(held.Source)}
	}
	return nil
}

// ClearInterfaceModule drops the interface module id of a wall thermostat on a
// plant without a boiler connection. The thermostat then gets a d/config 2.05
// without 015d: the 2.05 wipes its config store first, so it holds no id and
// starts no module, and the relay is not driven again. A report of an id is not
// learned until an operator sets one. current names the held id, as in
// SetInterfaceModule. The firmware writes 015d=0 back, which is the relay on
// hardware type 2, when the document has no zone record with a nonzero zone id,
// so a thermostat in no zone is refused.
func (e *EmuState) ClearInterfaceModule(dev *Device, current *uint16) error {
	if dev.Kind != KindThermostat {
		return errors.New("tado: only a wall thermostat has an interface module id")
	}
	if e.inst == nil || !e.inst.Options.NoBoilerSet() {
		return errors.New("tado: only a plant without a boiler connection (no_boiler) clears the interface module id: " +
			"without an id the thermostat drives no boiler")
	}
	if err := e.checkHeldModule(dev, current); err != nil {
		return err
	}
	if !inZone(e.inst, dev) {
		return errors.New("tado: the thermostat is in no zone: without a zone record its firmware writes the id 0 back, " +
			"which starts the relay")
	}
	key := hexEUI(dev.WireEUI())
	delete(e.moduleID, key)
	delete(e.moduleSource, key)
	delete(e.moduleIssue, key)
	e.moduleCleared[key] = true
	e.moduleLearned = true
	e.refreshThermostatDocument(dev)
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// inZone reports a 015e record of a nonzero zone for dev. After the wipe of a
// d/config 2.05 without one, the thermostat's default builder writes 015d=0,
// which is the relay on hardware type 2.
func inZone(in *Install, dev *Device) bool {
	return slices.ContainsFunc(initialNodeTable(in, dev), func(r NodeTableRec) bool { return r.Node != 0 })
}

// InterfaceModuleState is the interface module id held for a wall thermostat.
// Module and Source are nil while the thermostat has none. Cleared says that
// an operator cleared the id: Module is nil and Source is "operator".
type InterfaceModuleState struct {
	Module  *uint16 `json:"module"`
	Family  string  `json:"family"`
	Source  *string `json:"source"`
	Cleared bool    `json:"cleared"`
}

// InterfaceModuleState returns the id held for a wall thermostat, its boiler
// bus family and where the id came from.
func (e *EmuState) InterfaceModuleState(dev *Device) InterfaceModuleState {
	key := hexEUI(dev.WireEUI())
	if e.moduleCleared[key] {
		source := sourceOperator
		return InterfaceModuleState{Family: InterfaceModuleFamily(clearedModule), Source: &source, Cleared: true}
	}
	v, ok := e.moduleID[key]
	if !ok {
		return InterfaceModuleState{Family: familyUnknown}
	}
	source := e.moduleSource[key]
	return InterfaceModuleState{Module: &v, Family: InterfaceModuleFamily(v), Source: &source}
}

// flagModule records a refused or suspicious interface module id and logs the
// warning once per change.
func (e *EmuState) flagModule(dev *Device, v uint16, refused bool, reason string) {
	key := hexEUI(dev.WireEUI())
	issue := InterfaceModuleIssue{Device: dev.Ref(), Module: v, Family: InterfaceModuleFamily(v), Refused: refused, Reason: reason}
	if old, ok := e.moduleIssue[key]; ok && old == issue {
		return
	}
	e.moduleIssue[key] = issue
	if !refused {
		e.log.Log("Config", dev.Ref(), "", rsnModuleWarning+"="+strconv.Itoa(int(v))+" "+reason, "")
	}
}

// InterfaceModuleIssues lists the wall thermostats whose last reported
// interface module id was refused or learned with a warning, and the stored ids
// a restore dropped, by device.
func (e *EmuState) InterfaceModuleIssues() []InterfaceModuleIssue {
	out := make([]InterfaceModuleIssue, 0, len(e.moduleIssue))
	for key, issue := range e.moduleIssue {
		if issue.Device == "" {
			issue.Device = key
			if e.inst != nil {
				if dev, err := e.inst.Resolve(key); err == nil {
					issue.Device = dev.Ref()
				}
			}
		}
		out = append(out, issue)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

// observeModuleID learns the interface module id a wall thermostat carries in
// its hvac/codes report, in a d/config document it sends, or in a response.
func (e *EmuState) observeModuleID(wire []byte, m *CoAPMessage, tlvs []TLV) {
	if e.inst == nil {
		return
	}
	res := normalizeResource(m.Path)
	if res != "hvac/codes" && res != "d/config" && !isResponseCode(m.Code) {
		return
	}
	v, ok := tlvU16(tlvs, interfaceModuleTag)
	if !ok {
		return
	}
	dev, err := e.inst.Resolve(hexEUI(wire))
	if err != nil || dev.Kind != KindThermostat {
		return
	}
	source := res
	if source == "" {
		source = "response " + m.Code
	}
	if e.learnModuleID(dev, v, source) {
		e.refreshThermostatDocument(dev)
	}
}

// refreshThermostatDocument rebuilds the document served to a wall thermostat
// on the interface module id it reported, or drops it when there is none. The
// document of a cleared id leaves 015d out.
func (e *EmuState) refreshThermostatDocument(dev *Device) {
	key := hexEUI(dev.WireEUI())
	w, ok := e.installConfigWrite(dev)
	if !ok {
		return
	}
	base := e.cfgDoc[key]
	if e.moduleCleared[key] {
		base.body = encodeTLVs(withoutTag(parseTLVList(base.body), interfaceModuleTag))
	}
	_, snap, err := e.mergeDeviceConfigOn(base, key, w)
	if err != nil {
		delete(e.cfgDoc, key)
		e.log.Log("Config", dev.Ref(), "", rsnBuildFail+" d/config "+err.Error(), "")
		return
	}
	e.setConfigDocument(key, snap)
}

// refreshThermostatDocuments runs refreshThermostatDocument on every declared
// wall thermostat, so a restored document never outlives the id it must carry.
func (e *EmuState) refreshThermostatDocuments() {
	if e.inst == nil {
		return
	}
	for i := range e.inst.Devices {
		if dev := &e.inst.Devices[i]; dev.Kind == KindThermostat {
			e.refreshThermostatDocument(dev)
		}
	}
}

func tlvU16(tlvs []TLV, tag string) (uint16, bool) {
	for _, t := range tlvs {
		if t.Tag == tag && len(t.Val) == 2 {
			return binary.BigEndian.Uint16(t.Val), true
		}
	}
	return 0, false
}

// TakeInterfaceModuleLearned reports whether a thermostat's interface module id
// was learned since the last call, so the owner persists it.
func (e *EmuState) TakeInterfaceModuleLearned() bool {
	learned := e.moduleLearned
	e.moduleLearned = false
	return learned
}

// BoilerReported reports whether a wall thermostat ever sent an hvac/mon boiler
// report. A thermostat with no module id drives no boiler bus, so it sends none.
func (e *EmuState) BoilerReported(dev *Device) bool {
	ns := e.nodes[hexEUI(dev.WireEUI())]
	return ns != nil && !ns.hvacMonAt.IsZero()
}

// LastSeen is when a frame of the device last arrived, zero before the first.
func (e *EmuState) LastSeen(dev *Device) time.Time {
	if ns := e.nodes[hexEUI(dev.WireEUI())]; ns != nil {
		return ns.LastSeen
	}
	return time.Time{}
}

// UnknownInterfaceModules names the declared wall thermostats whose interface
// module id is not known yet. Each of them is served the d/config document
// without tag 015d. A cleared id is known: it is none.
func (e *EmuState) UnknownInterfaceModules() []string {
	if e.inst == nil {
		return nil
	}
	var out []string
	for i := range e.inst.Devices {
		dev := &e.inst.Devices[i]
		if dev.Kind != KindThermostat {
			continue
		}
		key := hexEUI(dev.WireEUI())
		if _, ok := e.moduleID[key]; !ok && !e.moduleCleared[key] {
			out = append(out, dev.Ref())
		}
	}
	sort.Strings(out)
	return out
}
