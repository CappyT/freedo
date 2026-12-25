import { transport, type ClientOptions } from './api.ts';
import { DAYS, type Block, type Day, type Group } from './schedule.ts';
import type { InstallZone } from './types.ts';

/**
 * The import of rooms and schedules from the tado cloud. The daemon does the login and the read, because
 * the cloud does not answer a page of another site. The calls are not in the client of api.ts: under Home
 * Assistant ingress the daemon serves them to an administrator only, and elsewhere they need the token.
 */
export interface CloudLogin {
	state: 'none' | 'pending' | 'expired' | 'ready';
	/** The page of tado where the user confirms the login, and the code that it shows. */
	url?: string;
	code?: string;
	interval_sec?: number;
	homes?: { id: number; name: string }[];
}

/** One block of the active timetable. A block that is off has no temperature. */
export interface CloudBlock {
	day_type: string;
	start: string;
	temperature_c: number | null;
}

export interface CloudRoom {
	id: number;
	/** The room of freedo that takes this one. Without it the daemon goes by the name. */
	number?: number;
	name: string;
	type: 'HEATING' | 'HOT_WATER';
	blocks: CloudBlock[];
	open_window?: { enabled: boolean; duration_sec: number };
	early_start?: boolean;
	device_overlay_end?: { type: string; duration_sec: number };
	away_temperature_c?: number;
}

export interface CloudSnapshot {
	timezone: string;
	zones: CloudRoom[];
}

/** tado answers one request after the other, and a home needs about five for each room. */
const READ_TIMEOUT_MS = 180_000;

export const startCloudLogin = (options: ClientOptions = {}) =>
	transport({ timeoutMs: 30_000, ...options }).request<CloudLogin>('POST', 'install/import/login');
export const cloudLogin = (options: ClientOptions = {}) =>
	transport({ timeoutMs: 60_000, ...options }).request<CloudLogin>('GET', 'install/import/login');
export const endCloudLogin = (options: ClientOptions = {}) =>
	transport(options).request<CloudLogin>('DELETE', 'install/import/login');
export const readCloudHome = (home: number, options: ClientOptions = {}) =>
	transport({ timeoutMs: READ_TIMEOUT_MS, ...options }).request<CloudSnapshot>('POST', 'install/import/read', { home });
export const importCloudRooms = (snapshot: CloudSnapshot, options: ClientOptions = {}) =>
	transport({ timeoutMs: 60_000, ...options }).request<{ zones: { number: number; create: boolean }[] }>(
		'POST',
		'install/import',
		snapshot
	);

/** Where a room of the cloud goes: nowhere, into a new room, or into the room with this number. */
export type CloudTarget = 'skip' | 'new' | number;

type TargetZone = Pick<InstallZone, 'number' | 'name' | 'kind'>;

const sameName = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

/** The rooms of freedo that can take this one. A home has one hot water zone. */
export function cloudTargets<Z extends TargetZone>(room: CloudRoom, zones: Z[]): { rooms: Z[]; canCreate: boolean } {
	if (room.type === 'HOT_WATER') {
		const rooms = zones.filter((z) => z.kind === 'hotwater');
		return { rooms, canCreate: rooms.length === 0 };
	}
	const rooms = zones.filter((z) => z.kind === 'heating');
	return { rooms, canCreate: !rooms.some((z) => sameName(z.name, room.name)) };
}

/** The room with the same name, or else a new one. The home has one hot water zone, whatever its name. */
export function defaultTarget(room: CloudRoom, zones: TargetZone[]): 'new' | number {
	const { rooms, canCreate } = cloudTargets(room, zones);
	if (canCreate) return 'new';
	return (rooms.find((z) => room.type === 'HOT_WATER' || sameName(z.name, room.name)) ?? rooms[0]!).number;
}

/** Two rooms of the cloud cannot go into the same room. */
export function clash(targets: CloudTarget[]): boolean {
	const numbers = targets.filter((t) => typeof t === 'number');
	return new Set(numbers).size !== numbers.length;
}

/**
 * The part of the snapshot that the user selected. A room for an existing one carries its number, because
 * two rooms can have the same name.
 */
export function selection(snapshot: CloudSnapshot, targets: CloudTarget[]): CloudSnapshot {
	return {
		timezone: snapshot.timezone,
		zones: snapshot.zones.flatMap((room, i) => {
			const target = targets[i] ?? 'skip';
			if (target === 'skip') return [];
			return [target === 'new' ? room : { ...room, number: target }];
		})
	};
}

const DAY_TYPES: Record<string, readonly Day[]> = {
	MONDAY_TO_SUNDAY: DAYS,
	MONDAY_TO_FRIDAY: DAYS.slice(0, 5),
	MONDAY: ['mon'],
	TUESDAY: ['tue'],
	WEDNESDAY: ['wed'],
	THURSDAY: ['thu'],
	FRIDAY: ['fri'],
	SATURDAY: ['sat'],
	SUNDAY: ['sun']
};

/** What a day does. The temperature of a block that is off has no effect, so it does not count. */
const daySign = (blocks: Block[]) => JSON.stringify(blocks.map((b) => [b.minute, b.enabled ? b.setpointC : null]));

/** The same week with one group for each different day, so days that do the same share a row. */
export function mergeDays(groups: Group[]): Group[] {
	const merged = new Map<string, Group>();
	for (const day of DAYS) {
		const blocks = groups.find((g) => g.days.includes(day))?.blocks;
		if (!blocks) continue;
		const sign = daySign(blocks);
		const group = merged.get(sign);
		if (group) group.days.push(day);
		else merged.set(sign, { key: merged.size, days: [day], blocks });
	}
	return [...merged.values()];
}

/** The week of a cloud room. Empty when the cloud gives no schedule. */
export function cloudWeek(room: CloudRoom): Group[] {
	const days = new Map<string, Block[]>();
	for (const b of room.blocks) {
		const [hour, minute] = b.start.split(':').map(Number);
		const block = { minute: hour! * 60 + minute!, setpointC: b.temperature_c ?? 0, enabled: b.temperature_c !== null };
		days.set(b.day_type, [...(days.get(b.day_type) ?? []), block]);
	}
	return mergeDays(
		[...days].map(([type, blocks], key) => ({
			key,
			days: [...(DAY_TYPES[type] ?? [])],
			blocks: blocks.sort((a, b) => a.minute - b.minute)
		}))
	);
}

/** One room setting. A window time of 0 and an away temperature of 5 C mean off. */
export type RoomSetting =
	| { key: 'window'; sec: number }
	| { key: 'earlyStart'; on: boolean }
	| { key: 'endRule'; rule: string; sec: number }
	| { key: 'away'; c: number };

const END_RULES: Record<string, string> = { MANUAL: 'manual', TADO_MODE: 'until_next', TIMER: 'timer' };
export const AWAY_OFF_C = 5;
/** The window time of a new room in the daemon. */
const WINDOW_SEC = 900;

function settingOf(zone: InstallZone, key: RoomSetting['key']): RoomSetting {
	switch (key) {
		case 'window':
			return { key, sec: zone.open_window_detection ? zone.open_window_duration_sec : 0 };
		case 'earlyStart':
			return { key, on: zone.early_start };
		case 'endRule': {
			const rule = zone.device_overlay_end ?? 'until_next';
			return { key, rule, sec: rule === 'timer' ? (zone.device_overlay_end_sec ?? 0) : 0 };
		}
		case 'away':
			return { key, c: zone.away_temperature_c ?? AWAY_OFF_C };
	}
}

/** The settings that the cloud gives. The import takes none for the hot water. */
function cloudSettings(room: CloudRoom, zone: InstallZone | undefined): RoomSetting[] {
	if (room.type === 'HOT_WATER') return [];
	const out: RoomSetting[] = [];
	const { open_window: w, device_overlay_end: end } = room;
	// Without a time from the cloud the import keeps the one of the room.
	if (w) out.push({ key: 'window', sec: w.enabled ? w.duration_sec || (zone?.open_window_duration_sec ?? WINDOW_SEC) : 0 });
	if (room.early_start !== undefined) out.push({ key: 'earlyStart', on: room.early_start });
	if (end) out.push({ key: 'endRule', rule: END_RULES[end.type] ?? end.type, sec: end.type === 'TIMER' ? end.duration_sec : 0 });
	if (room.away_temperature_c !== undefined) out.push({ key: 'away', c: room.away_temperature_c });
	return out;
}

export interface RoomChange {
	/** The week that the import changes. Null when the room keeps the one it has. */
	week: Group[] | null;
	settings: { before: RoomSetting | null; after: RoomSetting }[];
	/** The room of freedo already holds everything that the cloud gives. */
	same: boolean;
}

/**
 * What the import changes. Without a zone the room is new. now is the week of the zone, null when it has no
 * schedule.
 */
export function roomChange(room: CloudRoom, zone?: InstallZone, now?: Group[] | null): RoomChange {
	const sign = (groups: Group[]) => JSON.stringify(mergeDays(groups).map((g) => [g.days, daySign(g.blocks)]));
	const cloud = cloudWeek(room);
	const week = cloud.length === 0 || (zone && now && sign(now) === sign(cloud)) ? null : cloud;
	const settings = cloudSettings(room, zone)
		.map((after) => ({ before: zone ? settingOf(zone, after.key) : null, after }))
		.filter(({ before, after }) => JSON.stringify(before) !== JSON.stringify(after));
	return { week, settings, same: zone !== undefined && week === null && settings.length === 0 };
}
