// Shapes of the daemon answers. docs/API.md names the fields and the Go views define them.

export type EndRule = 'manual' | 'timer' | 'until_next' | 'until_auto_change';
export type ZoneKind = 'heating' | 'hotwater';
export type DeviceKind = 'valve' | 'thermostat' | 'sensor' | 'bridge';

/** The interface module id of a wall thermostat. Module and source are null while it has none. The PUT answers with this alone. */
export interface InterfaceModuleState {
	module: number | null;
	family: string;
	source: string | null;
	/** An operator cleared the id: module is null on purpose. */
	cleared?: boolean;
}

/** The GET adds the ids the daemon accepts, by id. */
export interface InterfaceModule extends InterfaceModuleState {
	known: { module: number; family: string }[];
}

export interface TimeZoneInfo {
	name: string;
	offsetMin: number;
	fallback: boolean;
}

export interface HealthDevice {
	device: string;
	short: string;
	kind: DeviceKind;
	label: string;
	batteryMV: number;
	lowBattery: boolean;
	fault: boolean;
	faultWord: number;
	/** The names of the faults in the fault word. `fault` is true when there is one. */
	faults: string[] | null;
	/** The names of the valve states that are a warning and no fault. */
	deviceWarnings: string[] | null;
	commsWarnings: string[] | null;
	offline: boolean;
	lastSeen: string | null;
	fallbackMode: number;
	/** The radio frames to the device and their acknowledgements in the window. An older daemon sends none. */
	link?: { windowSec: number; tx: number; txAcked: number; weak: boolean };
}

export interface ZoneFallback {
	zone: number;
	mode: number;
	name: string;
	source: string;
	since: string;
}

/** Where the receiver calibration stands. readings and want come only while it measures. */
export interface Calibration {
	state: 'stored' | 'measuring' | 'measured';
	readings?: number;
	want?: number;
}

/** A device that raises at least one alert. The boiler fault carries its codes on the heat source. */
export interface HealthAlert {
	device: string;
	short: string;
	label: string;
	alerts: string[];
	/** With heatDemandLost: the numbers of the rooms whose heat demand the thermostat no longer observes. */
	zones?: number[];
	/** With boilerFault: the OEM fault codes of the boiler. Empty for a fault with no code. */
	faultCodes?: number[];
	/** With boilerFault: the OEM diagnostic code, null when the report holds none. */
	diagnosticCode?: number | null;
}

export interface Health {
	ok: boolean;
	/** The version of the daemon, "dev" on a build with no release stamp. */
	version?: string;
	engine?: string;
	mode: 'live' | 'replay' | 'mock';
	tx: boolean;
	txArmed: boolean;
	transmitAllowed: boolean;
	bridgePresent: boolean;
	startedAt: string;
	uptimeSec: number;
	away: boolean;
	unhandled: number;
	rxQueue: number;
	radioError?: string;
	fsctrl0?: string;
	/** Serial replies of the bridge lost since the start. Live mode only. */
	serialErrors?: number;
	calibrated?: boolean;
	/** The receiver calibration. Live mode only. */
	calibration?: Calibration;
	frames: number;
	micFails: number;
	routerAdvertsSent: number;
	downlink: {
		sent: number;
		delivered: number;
		dropped: number;
		/** Live radio only: jobs that sent a frame and their estimated time on air, by kind, since the start. */
		kinds?: Record<string, { attempts: number; airtimeMs: number }>;
	};
	queue: { pending: number; awaitingCSL: number; flowPending: number; zoneProxies: number };
	devices: HealthDevice[];
	alerts: HealthAlert[];
	zoneFallback: ZoneFallback[];
	timezone?: TimeZoneInfo;
	interfaceModuleUnknown?: string[];
	/** Present while a daemon that transmits waits after an import. Such an answer carries no state. */
	importWait?: { leftSec: number };
}

export interface WindowView {
	open: boolean;
	source: string | null;
	since: string | null;
	deadline: string | null;
	undelivered: string[];
}

export interface Overlay {
	kind: string;
	rule: EndRule;
	on: boolean;
	setpointC: number | null;
	endsAt: string | null;
}

export interface Target {
	targetC: number | null;
	source: 'program' | 'overlay' | 'boost' | 'window' | 'away' | null;
	overlay: Overlay | null;
	programC: number | null;
	programOff: boolean;
	boost: boolean;
	known: boolean;
	on: boolean;
	/** The daemon holds a weekly program for the zone. A daemon without the field leaves it undefined. */
	hasProgram?: boolean;
}

/** A push of a room temperature that a zone refused because a device owns the zone. */
export interface RefusedReading {
	source: string | null;
	at: string;
	ageSec: number;
}

/** The room temperature that an outside sensor gives a heating zone. docs/API.md, "External room temperature". */
export interface ExternalTemp {
	tempC: number | null;
	at: string | null;
	ageSec: number | null;
	source: string | null;
	/** The reading is older than the limit and no longer drives the zone. */
	stale: boolean;
	inUse: boolean;
	deviceC: number | null;
	/** The last push the zone refused, null when there is none or it is old. Absent on a daemon without the field. */
	refused?: RefusedReading | null;
}

export interface DeclaredZone {
	number: number;
	name: string;
	kind: ZoneKind;
	members: string[];
	circuit?: number;
	reporter?: string;
	measuringDevice?: string;
	writer?: string;
	window?: WindowView;
	target: Target;
	/** Heating zones only. */
	externalTemp?: ExternalTemp;
}

export interface ZoneDemand {
	Number: number;
	Name: string;
	Kind: ZoneKind;
	Circuit: number;
	DemandPct: number;
	HeatPct: number;
	TempC: number;
	UpdatedUnix: number;
	FallbackMode: number;
	Fallback: string;
}

export interface Zones {
	declared: DeclaredZone[];
	demand: ZoneDemand[];
}

export interface DisplaySettings {
	orientation?: string;
	notification: boolean;
}

export interface NodeView {
	Short: string;
	Serial: string;
	Room: string;
	TempC: number;
	SetpointC: number;
	HumidityPct: number;
	Telemetry: Record<string, string> | null;
	BatteryMV: number;
	BatteryPct: number;
	/** When the daemon last read a frame or an acknowledgement of the device, in Unix seconds. 0 before the first one. */
	LastSeenUnix: number;
	/** The frame counter of the last frame of the device that the daemon read under the network key. */
	RxCounter: number;
	/** A request of the device carried the session that the daemon served it. */
	SessionAdopted: boolean;
	LowBattery: boolean;
	Fault: boolean;
	Faults: string[] | null;
	DeviceWarnings: string[] | null;
	CommsWarnings: string[] | null;
	Offline: boolean;
	ChildLock: boolean | null;
	Display?: DisplaySettings | null;
}

export interface Home {
	away: boolean;
	scheduled: Record<string, number>;
	scheduledOff: Record<string, boolean>;
	/** The active program preset. A daemon before schema 8 leaves it absent. */
	preset?: { id: number; name: string };
}

/** One program preset: the home and away programs of every zone. */
export interface Preset {
	id: number;
	name: string;
	active: boolean;
}

export interface FlowCircuit {
	id: number;
	curve: boolean;
	defaultCurve: boolean;
	adapt: boolean;
	computedC: number | null;
	servedC: number | null;
	minC: number;
	maxC: number;
	changedAt: string | null;
	fetched: boolean;
	adaptedC: number | null;
	adaptReason: string | null;
	reductionC: number | null;
}

export interface GasMeterEntry {
	/** RFC3339, the time the user took the reading. */
	at: string;
	reading: number;
	/** The fuel counter when the reading was taken. */
	estimate: number;
}

/** The real meter the user reads, with the value the daemon extrapolates between readings. */
export interface GasMeter {
	value: number;
	lastReading: number;
	lastReadingAt: string;
	readings: number;
	factor: number;
	/** 2 when a factor was learned, else 0. */
	factorReadings: number;
	/** Oldest first. */
	entries: GasMeterEntry[];
}

export interface GasEstimate {
	running: boolean;
	reason: string | null;
	flowM3H: number;
	totalM3: number;
	unit: string;
	/** Null while no reading is stored. */
	meter: GasMeter | null;
}

export interface EnergyEstimate {
	running: boolean;
	reason: string | null;
	powerKW: number;
	totalKWh: number;
	maxPowerKW: number | null;
	reportedAt: string | null;
	gas: GasEstimate;
}

export interface Boiler {
	Present: boolean;
	BusType: string;
	FlowC: number | null;
	DHWC: number | null;
	/** The hot water setpoint that the thermostat reports. The daemon does not set it. */
	DHWSetpointC?: number | null;
	ModulationPct: number | null;
	/** The burner flag of the boiler. It is false also while the boiler reports no flag: see Mon. */
	Active: boolean;
	/** The heating circuit calls for heat (tag 2090). It does not say that the burner runs. */
	HeatActive: boolean;
	/** The monitor values of the boiler by name. flame_on is absent while the boiler reports no burner state. */
	Mon?: Record<string, number | null> | null;
	CircuitDemandPct: number;
	ReturnC: number | null;
	OutsideC: number | null;
	ControlSetpointC: number | null;
	MaxChSetpointC: number | null;
	ChPressureBar: number | null;
	BurnerStarts: number | null;
	BurnerHoursMin: number | null;
	/** True when the last hvac/codes report holds a fault, with or without a code. Null before a report. */
	Fault: boolean | null;
	/** The known fault codes of that report, null before one. A fault can have none. */
	FaultCodes: number[] | null;
	/** The OEM diagnostic code of that report, null when it holds none. It is no fault. */
	DiagnosticCode: number | null;
	/** True while a circuit demands heat and the boiler data did not change for 70 minutes. */
	DataStale: boolean;
	/** The time of the last boiler report, RFC 3339. Null before a report. An older daemon sends none. */
	ReportAt?: string | null;
	/** The time of the last report of the circuit demand, RFC 3339. Null before a report. */
	CircuitDemandAt?: string | null;
	flowLimit: {
		defaultC: number | null;
		/** meanC: the 24 hour mean that the default curve follows. An older daemon sends none. */
		outdoor: { tempC: number; meanC?: number | null; ageSec: number; stale: boolean } | null;
		circuits: FlowCircuit[];
	};
	energy: EnergyEstimate;
}

export interface Circuit {
	ID: number;
	Name: string;
	HeatSource: string;
}

export interface ScheduleEntry {
	minute: number;
	setpoint_c: number;
	enabled: boolean;
}

export interface ScheduleProgram {
	days: string[];
	mask: number;
	entries: ScheduleEntry[];
}

/** One zone of GET /api/presets/{id}/schedules. A mode without a program is null. */
export interface PresetZoneSchedules {
	zone: number;
	name: string;
	kind: ZoneKind;
	home: ScheduleProgram[] | null;
	away: ScheduleProgram[] | null;
	/** The block the preset holds now in the current home state, null when none is in force. */
	inForce: { mode: 'home' | 'away'; setpointC: number; off: boolean } | null;
}

export interface PresetSchedules {
	preset: Preset;
	zones: PresetZoneSchedules[];
}

export interface ScheduleView {
	zone: number;
	members: string[];
	programs: ScheduleProgram[];
	/** The mode and the preset the answer belongs to. A daemon before schema 8 leaves them absent. */
	mode?: 'home' | 'away';
	preset?: number;
}

export interface Queued {
	queued: boolean;
	pending: number;
}

/** One decoded value of a valve debug statistics answer. name is absent for a tag freedo does not name. */
export interface DebugStat {
	tag: string;
	name?: string;
	value: number;
}

/** The function of the valve debug statistics: 10 gives the RTC ticks spent in each state, 11 the radio counters. */
export type DebugStatsFn = 10 | 11;

/**
 * GET /api/nodes/{id}/dbg/stats. code is the code of the last answer. stats and received_at come from the
 * last 2.05. share (function 10) and delta (function 11) compare the last two 2.05 answers.
 */
export interface DebugStats {
	f: DebugStatsFn;
	pending: boolean;
	code?: string;
	received_at?: string;
	stats?: DebugStat[];
	decode_error?: string;
	share?: { interval_s: number; awake_pct: number; tx_pct: number; rx_pct: number };
	/** Function 11 only: the change of each counter between the last two 2.05 answers. */
	delta?: { interval_s: number; stats: DebugStat[] };
}

/** GET /api/install: the fields the dashboard reads. */
export type FuelUnit = 'm3' | 'l' | 'kg';

/** A weather curve of one circuit: two points from outdoor temperature to flow limit, clamped to min_c and max_c. */
export interface FlowCurve {
	enabled: boolean;
	points: [{ outdoor_c: number; flow_c: number }, { outdoor_c: number; flow_c: number }];
	min_c: number;
	max_c: number;
}

/** The options of the boiler and of its flow limit. PUT /api/install/boiler writes them; null removes a value. */
export interface BoilerOptions {
	boiler_max_power_kw: number | null;
	boiler_min_power_kw: number;
	boiler_max_gas_m3h: number | null;
	boiler_min_gas_m3h: number | null;
	fuel_unit: FuelUnit;
	flow_limit_c: number | null;
	flow_default_curve: boolean;
	flow_auto_adapt: boolean;
	/** The plant has no boiler connection: no room needs a circuit. */
	no_boiler: boolean;
	/** Keyed by circuit id. */
	flow_curves: Record<string, FlowCurve>;
	outdoor_max_age_sec: number;
	flow_hysteresis_c: number;
	flow_min_interval_sec: number;
}

/** What PUT /api/install/boiler accepts. A curve set to null removes it. */
export type BoilerPatch = Partial<Omit<BoilerOptions, 'boiler_min_power_kw' | 'flow_curves'>> & {
	boiler_min_power_kw?: number | null;
	flow_curves?: Record<string, FlowCurve | null>;
};

export interface InstallInfo extends BoilerOptions {
	rev: number;
	/** Age at which a room temperature from Home Assistant expires. */
	room_temp_max_age_sec?: number;
	/** The IANA zone of the installation, empty while the daemon follows its host. */
	timezone: string;
	utc_offset_min: number | null;
	warnings: string[];
	counts: { devices: number; zones: number; circuits: number };
}

/** A device row of the installation. eui is the wire EUI in hexadecimal. */
export interface InstallDevice {
	eui: string;
	short: string;
	kind: DeviceKind;
	serial: string;
	label: string;
	/** The one zone number the device answers to, null when the installation states none. */
	zone: number | null;
}

/** A zone row of the installation. The references are wire EUIs. */
export interface InstallZone {
	number: number;
	name: string;
	kind: ZoneKind;
	members: string[];
	circuit: number | null;
	reporter: string | null;
	measuring_device: string | null;
	/** The device that holds the elected role of a device-owned heating zone, null when none does. */
	elected: string | null;
	/** Whether the installation declares the elected device or freedo chose it. */
	elected_source: 'declared' | 'default' | null;
	open_window_detection: boolean;
	open_window_duration_sec: number;
	early_start: boolean;
	/** The fields below are null on the hot water zone, which has none of these options. */
	device_overlay_end: 'manual' | 'until_next' | 'timer' | null;
	device_overlay_end_sec: number | null;
	/** How a manual offset reaches the valve. */
	offset_mode: 'config' | 'dbg2' | null;
	/** Null on the hot water zone. */
	owner: ZoneOwner | null;
	away_temperature_c: number | null;
	/** The total nominal radiator power in watts. Null while unset and on the hot water zone. */
	radiator_w: number | null;
	/** The name of the air volume that the room shares with others, such as an open space. Null while unset and on the hot water zone. */
	shared_space: string | null;
	/** The controller gains. Null on the hot water zone. */
	pid: Pid | null;
}

/** The controller gains of a heating zone, each 0 to 65535. */
export interface Pid {
	kp: number;
	ki: number;
	kd: number;
}

/** GET /api/zones/{n}/pid-suggestion: the plant fit of a room and the gains it suggests. The route writes nothing. */
export interface PidSuggestion {
	zone: number;
	minEpisodes: number;
	minR2: number;
	heatUsed: number;
	coolUsed: number;
	/** True with at least minEpisodes heat episodes used and R2 of at least minR2. */
	confident: boolean;
	/** Set for a zone that a device owns: the estimate is weak for this reason, whatever the fit. */
	reason?: string;
	model: { gainCPerPct: number; tauSec: number; deadTimeSec: number; rmseC: number; r2: number } | null;
	lossPerHour: number | null;
	suggested: (Pid & { tcSec: number; kcPctPerC: number; tiSec: number; tdSec: number }) | null;
	current: Pid;
	episodes: { kind: 'heat' | 'cool'; startedMs: number; used: boolean; skipped?: string }[];
}

/** Who owns a heating zone: the elected demand reporter, or freedo on the room temperature of Home Assistant. */
export type ZoneOwner = 'device' | 'coordinator';

/** The option fields of PATCH /api/install/zones/{n} that the dashboard writes. */
export interface ZoneOptionsPatch {
	open_window_detection?: boolean;
	open_window_duration_sec?: number;
	early_start?: boolean;
	device_overlay_end?: 'manual' | 'until_next' | 'timer';
	device_overlay_end_sec?: number;
	offset_mode?: 'config' | 'dbg2';
	owner?: ZoneOwner;
	away_temperature_c?: number;
	/** Null clears it. */
	radiator_w?: number | null;
	/** 1 to 32 characters of letters, digits, space, - or _. Null clears it. */
	shared_space?: string | null;
	/** Null restores the default gains. */
	pid?: Pid | null;
}

export interface InstallCircuit {
	id: number;
	name: string;
	heat_source: string;
}

export type RemovalEffectName = 'member' | 'hot_water' | 'last_member' | 'reporter' | 'measuring_device' | 'heat_source';

export interface RemovalEffect {
	effect: RemovalEffectName;
	zone?: number;
	circuit?: number;
}

/** GET /api/install/devices/{ref}/removal. forceable is false while the device is a heat source. */
export interface Removal {
	device: InstallDevice;
	effects: RemovalEffect[];
	forceable: boolean;
}

/** A device that the open pair window heard under the pairing key. */
export interface PairJoiner {
	eui: string;
	short: string;
	/** The label of the device when the installation declares it, else empty. */
	label: string;
	/** When the daemon last heard the device ask to join, as an RFC 3339 time. */
	lastSeen: string;
	frames: number;
}

export interface PairWindow {
	open: boolean;
	until?: string;
	/** The bridge answers the beacon requests of the window by itself (firmware v2.9 or later). */
	responder: boolean;
	joiners: PairJoiner[];
}

/** GET /api/history: the switch of the statistics, what they hold and the fuel price. */
/** The firmware of the radio bridge (GET /api/bridge/firmware). */
export interface BridgeFirmware {
	/** The build that runs on the bridge, null while no radio runs. */
	installed: string | null;
	/** The build that comes with freedo, null without one. */
	available: string | null;
	/** The two differ and the bridge can take the update now. */
	update: boolean;
	/** The available build is a later version than the installed one. */
	newer: boolean;
	/** The board on the serial port has no usable firmware, and freedo can write it over USB. */
	install: boolean;
	/** The serial port of the bridge, null on a network link and without a radio. */
	port: string | null;
	/** The browser can write the firmware to a board at its own USB port. */
	web_flash: boolean;
	/** freedo can move to the Wi-Fi link of a bridge by itself, because it runs as the add-on. */
	link: boolean;
	/** running during an update, done or failed after the last one. */
	state: 'idle' | 'running' | 'done' | 'failed';
	percent?: number;
	error?: string;
	/** The add-on has the Wi-Fi link in its options, but it did not restart by itself. */
	restart_addon?: boolean;
}

export interface HistoryInfo {
	/** False without a state database: the statistics need one. */
	available: boolean;
	enabled: boolean;
	/** Why an enabled history has no file, else null. */
	error: string | null;
	/** The time of the oldest sample, null before the first. */
	since: string | null;
	sizeBytes: number;
	intervalSec: number;
	sampleDays: number;
	dayMonths: number;
	/** The price of one fuel unit, null while unset. */
	fuelPrice: number | null;
	/** An ISO 4217 code. */
	currency: string;
	/** The comfort target from which the consumption advisor suggests a degree less. */
	comfortMaxC?: number;
}

export interface HistoryPatch {
	enabled?: boolean;
	/** Removes the stored statistics. It needs enabled false. */
	delete?: boolean;
	fuelPrice?: number | null;
	currency?: string;
	/** 16 to 25 C; null returns to the default. */
	comfortMaxC?: number | null;
}

export type AdviceKind = 'window' | 'vent' | 'away' | 'setpoint' | 'setback' | 'unreachable' | 'short_cycle';
export type AdviceConfidence = 'high' | 'medium' | 'low';

/** An estimate in the fuel unit, or in money, with the range of its uncertainty. */
export interface Estimate {
	value: number;
	low: number;
	high: number;
}

export interface AdviceZoneSplit {
	zone: number;
	fuel: number;
	/** The share of the heating fuel, 0 to 1. */
	share: number;
	fuelPerDegreeHour: number | null;
}

/** Where the fuel of a window went. weighted is false while the rooms count equally. */
export interface AdviceSplit {
	fuel: number;
	heating: number;
	hotWater: number;
	unattributed: number;
	weighted: boolean;
	zones: AdviceZoneSplit[];
}

export interface AdviceModel {
	validDays: number;
	usable: boolean;
	reason?: string;
	fuelPerDegreeHour: number | null;
	fuelPerDegreeHourErr: number | null;
	fuelPerDayOffset: number | null;
	r2: number | null;
}

export interface VentPeriod {
	startMs: number;
	endMs: number;
	riseC: number;
	humidityDropPct: number;
}

/** What backs an advice, by kind. window and away carry none. */
export interface AdviceEvidence {
	periods?: VentPeriod[];
	targetC?: number;
	thresholdC?: number;
	/** Minutes of the day, for the typical block of the setpoint advice. */
	fromMin?: number;
	toMin?: number;
	comfortC?: number;
	setbackC?: number;
	proposedC?: number;
	hoursPerDay?: number;
	gapC?: number;
	days?: number;
	startsPerBurnerHour?: number;
}

export interface Advice {
	id: string;
	kind: AdviceKind;
	zones: number[];
	hours: number;
	/** Null for unreachable and short_cycle, and while the model is not usable. */
	fuel: Estimate | null;
	/** The fuel times the price. Null without a price. */
	cost: Estimate | null;
	confidence: AdviceConfidence;
	evidence: AdviceEvidence;
}

/** GET /api/history/advice: the split of the fuel and the suggestions, highest saving first. */
export interface HistoryAdvice {
	days: number;
	from: string;
	to: string;
	unit: string;
	fuelPrice: number | null;
	currency: string;
	split: AdviceSplit;
	model: AdviceModel;
	advice: Advice[];
}

/** One zone at one sample time. A null field had no value then. */
export interface HistorySample {
	atMs: number;
	tempC: number | null;
	targetC: number | null;
	on: boolean;
	humidityPct: number | null;
	demandPct: number | null;
	window: boolean;
	away: boolean;
	/** The outdoor temperature at the same time. Absent from a daemon before statistics schema 2. */
	outdoorC?: number | null;
}

/** A finished heat-up: a rise of the program target, from the start to the settling. */
export interface HeatUp {
	startedMs: number;
	endedMs: number;
	startC: number;
	targetC: number | null;
	/** When the room reached the target, null when it never did. */
	crossedMs: number | null;
	deadTimeSec: number | null;
	overshootC: number | null;
	settlingSec: number | null;
	endReason: string;
}

/** GET /api/history/zones/{n}: one local day of one zone. */
export interface ZoneHistory {
	zone: number;
	date: string;
	from: string;
	to: string;
	intervalSec: number;
	/** The local date of the oldest sample of the zone, null before the first. */
	first: string | null;
	samples: HistorySample[];
	episodes: HeatUp[];
}

/** What one local day counted. fuel is the estimate times the meter factor of that day. */
export interface DayTotal {
	day: string;
	fuel: number;
	fuelEstimate: number;
	heatKWh: number;
	burnerMin: number;
	/** The means of the day and the share of its 5-minute slots with a sample. Null for a day counted before they existed. */
	outdoorC?: number | null;
	indoorC?: number | null;
	coverage?: number | null;
	/** Null when the boiler reports no start counter. */
	burnerStarts?: number | null;
}

/** GET /api/history/energy. */
export interface EnergyHistory {
	from: string;
	to: string;
	unit: string;
	fuelPrice: number | null;
	currency: string;
	days: DayTotal[];
}
