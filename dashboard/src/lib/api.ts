import type { BridgeLink, Network } from './esp32.ts';
import type {
	BridgeFirmware,
	Boiler,
	Calibration,
	BoilerPatch,
	Circuit,
	DebugStats,
	DebugStatsFn,
	EndRule,
	EnergyHistory,
	GasMeter,
	Health,
	HistoryAdvice,
	HistoryInfo,
	HistoryPatch,
	Home,
	InstallCircuit,
	InstallDevice,
	InstallInfo,
	InstallZone,
	InterfaceModule,
	InterfaceModuleState,
	NodeView,
	PidSuggestion,
	PairWindow,
	Preset,
	PresetSchedules,
	Queued,
	Removal,
	ScheduleView,
	WindowView,
	ZoneKind,
	ZoneOptionsPatch,
	ZoneHistory,
	Zones
} from './types.ts';

export class ApiError extends Error {
	constructor(
		readonly status: number,
		message: string,
		readonly body?: unknown
	) {
		super(message);
	}
}

export interface ClientOptions {
	/** Document the API paths are relative to. The default is the base of the page. */
	base?: string;
	fetch?: typeof fetch;
	token?: () => string | null;
	/** Called on a 401 answer, with whether the request carried a token. */
	onUnauthorized?: (sentToken: boolean) => void;
	timeoutMs?: number;
}

/** How a setpoint or an off command ends: the rule names of the API. */
export interface EndSpec {
	mode: EndRule;
	durationSec?: number;
}

/** Which program of which preset a schedule route reads or writes. Both default to home and the active preset. */
export interface ScheduleQuery {
	mode?: 'home' | 'away';
	preset?: number;
}

export interface Command extends Queued {
	zone?: number;
	target?: string;
}

/**
 * API calls are relative to the document, so the same build works at the root of
 * the daemon and under a prefix such as the Home Assistant ingress path.
 */
export function transport(options: ClientOptions) {
	const doFetch = options.fetch ?? ((...args: Parameters<typeof fetch>) => fetch(...args));
	const timeoutMs = options.timeoutMs ?? 15_000;

	function url(path: string): string {
		const base = options.base ?? (typeof document === 'undefined' ? 'http://localhost/' : document.baseURI);
		return new URL('api/' + path, base).href;
	}

	async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
		const headers: Record<string, string> = { Accept: 'application/json' };
		const token = options.token?.() ?? null;
		if (token) headers.Authorization = 'Bearer ' + token;
		if (body !== undefined) headers['Content-Type'] = 'application/json';
		let response: Response;
		try {
			response = await doFetch(url(path), {
				method,
				headers,
				body: body === undefined ? undefined : JSON.stringify(body),
				signal: AbortSignal.timeout(timeoutMs)
			});
		} catch (error) {
			throw new ApiError(0, error instanceof Error ? error.message : 'network error');
		}
		const text = await response.text();
		let parsed: unknown;
		try {
			parsed = text === '' ? undefined : JSON.parse(text);
		} catch {
			parsed = undefined;
		}
		if (response.status === 401) options.onUnauthorized?.(token !== null);
		if (!response.ok) {
			const message =
				typeof parsed === 'object' && parsed !== null && 'error' in parsed
					? String((parsed as { error: unknown }).error)
					: response.statusText || 'HTTP ' + response.status;
			throw new ApiError(response.status, message, parsed);
		}
		return parsed as T;
	}

	return { url, request };
}

/**
 * The calls of the dashboard. internal/daemon/ingress_routes.json lists the same method and path pairs:
 * Home Assistant ingress accepts those without a token.
 */
export function createClient(options: ClientOptions = {}) {
	const { url, request } = transport(options);

	const zone = (n: number) => 'zones/' + n;
	const device = (ref: string) => 'install/devices/' + encodeURIComponent(ref);
	const installZone = (n: number) => 'install/zones/' + n;
	const circuit = (id: number) => 'install/circuits/' + id;

	return {
		url,
		health: async (): Promise<Health> => {
			try {
				return await request<Health>('GET', 'health');
			} catch (error) {
				// A busy engine or a lost radio answers 503 with the health body.
				if (error instanceof ApiError && error.status === 503 && isHealth(error.body)) return error.body;
				throw error;
			}
		},
		zones: () => request<Zones>('GET', 'zones'),
		roomOrder: () => request<{ rooms: number[] }>('GET', 'room-order'),
		setRoomOrder: (rooms: number[]) => request<{ rooms: number[] }>('PUT', 'room-order', { rooms }),
		nodes: () => request<NodeView[]>('GET', 'nodes'),
		home: () => request<Home>('GET', 'home'),
		boiler: () => request<Boiler>('GET', 'boiler'),
		circuits: () => request<Circuit[]>('GET', 'circuits'),
		/** The programs of a zone, or null while the named mode holds none. */
		schedule: async (n: number, query: ScheduleQuery = {}): Promise<ScheduleView | null> => {
			try {
				return await request<ScheduleView>('GET', zone(n) + '/schedule' + scheduleQuery(query));
			} catch (error) {
				if (error instanceof ApiError && error.status === 404) return null;
				throw error;
			}
		},
		putSchedule: (n: number, programs: unknown, query: ScheduleQuery = {}) =>
			request<ScheduleView>('PUT', zone(n) + '/schedule' + scheduleQuery(query), { programs }),
		deleteSchedule: (n: number, query: ScheduleQuery = {}) =>
			request<ScheduleView>('DELETE', zone(n) + '/schedule' + scheduleQuery(query)),
		setpoint: (n: number, setpointC: number, end: EndSpec) =>
			request<Command>('POST', zone(n) + '/setpoint', { setpointC, ...endBody(end) }),
		off: (n: number, end: EndSpec) => request<Command>('POST', zone(n) + '/off', endBody(end)),
		auto: (n: number) => request<Command>('POST', zone(n) + '/auto', {}),
		boost: (n: number, on: boolean) => request<Command>('POST', zone(n) + '/boost', { on }),
		/** A close is a reset by a person: it also ends a window that a valve detected. */
		window: (n: number, open: boolean) => request<WindowView>('POST', zone(n) + '/window', open ? { open } : { open, reset: true }),
		setAway: (away: boolean) => request<Home & { queued: number }>('PATCH', 'home', { away }),
		/** The program presets, in creation order. Exactly one carries active. */
		presets: () => request<{ presets: Preset[] }>('GET', 'presets'),
		/** Creates a preset with a copy of the active one, or of copyFrom. */
		createPreset: (name: string, copyFrom?: number) =>
			request<Preset>('POST', 'presets', copyFrom === undefined ? { name } : { name, copy_from: copyFrom }),
		renamePreset: (id: number, name: string) => request<Preset>('PATCH', 'presets/' + id, { name }),
		/** Removes a preset and its programs. The active preset answers 409. */
		deletePreset: (id: number) => request<{ dropped: number }>('DELETE', 'presets/' + id),
		/** Every program of one preset, zone by zone, with the block it holds now. */
		presetSchedules: (id: number) => request<PresetSchedules>('GET', 'presets/' + id + '/schedules'),
		activatePreset: (id: number) =>
			request<{ id: number; name: string; active: boolean; queued: number }>('POST', 'presets/' + id + '/activate'),
		/** The label of a device is unique in the installation, compared without case. */
		renameDevice: (ref: string, label: string) =>
			request<{ rev: number; device: unknown }>('PUT', device(ref) + '/label', { label }),
		flow: (tempC: number, circuit?: number) =>
			request<Command>('POST', 'boiler/flow', circuit === undefined ? { tempC } : { tempC, id: circuit }),
		/** Records a gas meter reading in the fuel unit. at defaults to now; replaced starts a new meter. */
		gasReading: (body: { reading: number; at?: string; replaced?: boolean }) =>
			request<GasMeter>('POST', 'boiler/gas/meter', body),
		/** Removes the last meter reading. The answer is null once no reading is left. */
		undoGasReading: () => request<GasMeter | null>('DELETE', 'boiler/gas/meter'),
		// The statistics.
		history: () => request<HistoryInfo>('GET', 'history'),
		setHistory: (patch: HistoryPatch) => request<HistoryInfo>('PUT', 'history', patch),
		/** One local day of a zone, YYYY-MM-DD; today by default. */
		zoneHistory: (n: number, date?: string) =>
			request<ZoneHistory>('GET', 'history/zones/' + n + (date ? '?date=' + encodeURIComponent(date) : '')),
		/** The daily totals from from to to, both YYYY-MM-DD and included; the kept months by default. */
		energyHistory: (from?: string, to?: string) => {
			const query = new URLSearchParams();
			if (from) query.set('from', from);
			if (to) query.set('to', to);
			const qs = query.toString();
			return request<EnergyHistory>('GET', 'history/energy' + (qs ? '?' + qs : ''));
		},
		/** The split of the fuel and the suggestions of the last 7, 28 or 90 days. It writes nothing. */
		historyAdvice: (days: 7 | 28 | 90 = 28) => request<HistoryAdvice>('GET', 'history/advice?days=' + days),
		childLock: (device: string, on: boolean) =>
			request<Command>('POST', 'nodes/' + encodeURIComponent(device) + '/childlock', { on }),
		/** Changes the notice of a remote change. A valve gets a d/config write, a wall thermostat reads its document again. */
		notification: (device: string, notification: boolean) =>
			request<Command>('PUT', 'nodes/' + encodeURIComponent(device) + '/notification', { notification }),
		identify: (device: string) => request<Command>('POST', 'nodes/' + encodeURIComponent(device) + '/identify', {}),
		/** Queues the restart of a valve or of the wall thermostat. The device keeps its key and joins again. */
		reboot: (device: string) => request<Command>('POST', 'nodes/' + encodeURIComponent(device) + '/reboot', {}),
		/** The last debug statistics of a valve that the daemon holds. It sends nothing to the valve. */
		debugStats: (device: string, f: DebugStatsFn) =>
			request<DebugStats>('GET', 'nodes/' + encodeURIComponent(device) + '/dbg/stats?f=' + f),
		/** Queues the read of the debug statistics: one message to the valve. */
		readDebugStats: (device: string, f: DebugStatsFn) =>
			request<Queued>('POST', 'nodes/' + encodeURIComponent(device) + '/dbg/stats?f=' + f, {}),

		/** The firmware of the radio bridge, and the one that comes with freedo. */
		bridgeFirmware: () => request<BridgeFirmware>('GET', 'bridge/firmware'),
		// The installation and the pairing.
		installInfo: () => request<InstallInfo>('GET', 'install'),
		/** An IANA name such as Europe/Rome. */
		setTimezone: (timezone: string) => request<{ rev: number }>('PUT', 'install/timezone', { timezone }),
		/** The boiler and flow limit options alone. The daemon checks them as PATCH /api/install does. */
		setBoiler: (patch: BoilerPatch) => request<{ rev: number; install: InstallInfo }>('PUT', 'install/boiler', patch),
		installDevices: async () => (await request<{ devices: InstallDevice[] }>('GET', 'install/devices')).devices,
		createDevice: (body: { eui: string; kind: 'valve' | 'thermostat' | 'sensor'; label: string }) =>
			request<{ device: InstallDevice }>('POST', 'install/devices', body),
		/** The one zone number a device answers to. Null removes the claim. */
		claimZone: (ref: string, zoneNumber: number | null) =>
			request<{ device: InstallDevice }>('PUT', device(ref) + '/zone', { zone: zoneNumber }),
		/** The interface module id of a wall thermostat, its boiler bus family, and the ids the daemon accepts. */
		interfaceModule: (ref: string) => request<InterfaceModule>('GET', device(ref) + '/interface_module'),
		/** What a delete of the device changes. */
		removal: (ref: string) => request<Removal>('GET', device(ref) + '/removal'),
		/** force releases the zone memberships of the device. It never releases a heat source. */
		deleteDevice: (ref: string, force: boolean) =>
			request<{ rev: number }>('DELETE', device(ref) + (force ? '?force=true' : '')),
		installZones: async () => (await request<{ zones: InstallZone[] }>('GET', 'install/zones')).zones,
		createZone: (body: { number: number; name: string; kind: ZoneKind; circuit?: number }) =>
			request<{ zone: InstallZone }>('POST', 'install/zones', body),
		patchZone: (n: number, patch: { name?: string; circuit?: number | null } & ZoneOptionsPatch) =>
			request<{ zone: InstallZone }>('PATCH', installZone(n), patch),
		/** The temperature correction of a heated room, -10 to 10 C. The offset mode of the room says how it applies. */
		setOffset: (n: number, offsetC: number) => request<unknown>('POST', zone(n) + '/offset', { offsetC }),
		/** The plant fit of a heated room and the gains it suggests. It writes nothing. */
		pidSuggestion: (n: number) => request<PidSuggestion>('GET', zone(n) + '/pid-suggestion'),
		deleteZone: (n: number) => request<{ rev: number }>('DELETE', installZone(n)),
		addMember: (n: number, ref: string) => request<{ members: string[] }>('POST', installZone(n) + '/members', { ref }),
		removeMember: (n: number, ref: string) =>
			request<{ members: string[] }>('DELETE', installZone(n) + '/members/' + encodeURIComponent(ref)),
		/** Elects the demand reporter or the measuring device of a zone. Null clears the election. */
		setRole: (n: number, role: 'reporter' | 'measuring', ref: string | null) =>
			ref === null
				? request<{ rev: number }>('DELETE', installZone(n) + '/' + role)
				: request<{ rev: number }>('PUT', installZone(n) + '/' + role, { ref }),
		installCircuits: async () => (await request<{ circuits: InstallCircuit[] }>('GET', 'install/circuits')).circuits,
		createCircuit: (body: { id: number; name: string; heat_source: string }) =>
			request<{ circuit: InstallCircuit }>('POST', 'install/circuits', body),
		patchCircuit: (id: number, patch: { name?: string; heat_source?: string }) =>
			request<{ circuit: InstallCircuit }>('PATCH', circuit(id), patch),
		deleteCircuit: (id: number) => request<{ rev: number }>('DELETE', circuit(id)),
		pairWindow: () => request<PairWindow>('GET', 'pair/window'),
		/** 0 closes the window. The daemon accepts at most 600 seconds. */
		openPairWindow: (seconds: number) => request<PairWindow>('POST', 'pair/window', { seconds }),
		/** Sends the pair command to the device with this wire EUI, under the network key of the installation. */
		pair: (target: string) => request<Command & { note?: string }>('POST', 'pair/devices/' + encodeURIComponent(target))
	};
}

export type Client = ReturnType<typeof createClient>;

/**
 * Forgets the stored receiver calibration and starts a new measurement. It is not a method of the
 * client: under Home Assistant ingress the daemon serves it to an administrator only, like the backup,
 * and elsewhere it needs the token.
 */
export function recalibrate(options: ClientOptions = {}): Promise<Calibration> {
	return transport(options).request<Calibration>('POST', 'radio/calibrate');
}

/**
 * Writes the firmware that comes with freedo to the radio bridge. The daemon restarts and the radio is
 * off until the update ends. With wifi the bridge also moves from USB to that network, and the add-on
 * restarts on the new link. Not a method of the client, like recalibrate.
 */
export function updateBridge(options: ClientOptions = {}, wifi?: Network): Promise<BridgeFirmware> {
	return transport(options).request<BridgeFirmware>('POST', 'bridge/firmware', wifi && { wifi });
}

/**
 * Moves the add-on to the Wi-Fi link of a bridge. The daemon first checks that it reaches the bridge,
 * and the add-on restarts after it. Not a method of the client, like recalibrate.
 */
export function linkBridge(link: BridgeLink, options: ClientOptions = {}): Promise<{ address: string; restart: boolean }> {
	return transport({ timeoutMs: 60_000, ...options }).request('POST', 'bridge/link', link);
}

/**
 * Sets the interface module id of a wall thermostat that lost it. It is not a method of the client: a
 * wrong id stops the boiler interface, so under Home Assistant ingress the daemon serves it to an
 * administrator only, and elsewhere it needs the token. A thermostat that holds an id takes a new one
 * only when current names the held id. The answer has no list of known ids: read the GET for that.
 */
export function setInterfaceModule(
	ref: string,
	module: number | null,
	options: ClientOptions = {},
	current?: number
): Promise<InterfaceModuleState> {
	return transport(options).request<InterfaceModuleState>(
		'PUT',
		'install/devices/' + encodeURIComponent(ref) + '/interface_module',
		current === undefined ? { module } : { module, current }
	);
}

/** timer carries durationSec; the other rules carry none. */
function endBody(end: EndSpec): { mode: EndRule; durationSec?: number } {
	return end.mode === 'timer' ? { mode: 'timer', durationSec: end.durationSec } : { mode: end.mode };
}

/** The query string of a schedule route. An absent field keeps the daemon default. */
function scheduleQuery(query: ScheduleQuery): string {
	const params = new URLSearchParams();
	if (query.mode !== undefined) params.set('mode', query.mode);
	if (query.preset !== undefined) params.set('preset', String(query.preset));
	const text = params.toString();
	return text === '' ? '' : '?' + text;
}

function isHealth(value: unknown): value is Health {
	return typeof value === 'object' && value !== null && 'ok' in value && 'mode' in value;
}
