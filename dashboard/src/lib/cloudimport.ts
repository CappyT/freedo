import { transport, type ClientOptions } from './api.ts';
import type { DeclaredZone } from './types.ts';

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

export interface CloudRoom {
	id: number;
	/** The room of freedo that takes this one. Without it the daemon goes by the name. */
	number?: number;
	name: string;
	type: 'HEATING' | 'HOT_WATER';
	blocks: unknown[];
	open_window?: unknown;
	early_start?: boolean;
	device_overlay_end?: unknown;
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

const sameName = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

/** The rooms of freedo that can take this one. A home has one hot water zone. */
export function cloudTargets(room: CloudRoom, zones: DeclaredZone[]): { rooms: DeclaredZone[]; canCreate: boolean } {
	if (room.type === 'HOT_WATER') {
		const rooms = zones.filter((z) => z.kind === 'hotwater');
		return { rooms, canCreate: rooms.length === 0 };
	}
	const rooms = zones.filter((z) => z.kind === 'heating');
	return { rooms, canCreate: !rooms.some((z) => sameName(z.name, room.name)) };
}

/** A new room is taken over. One that exists stays as it is until the user decides. */
export function defaultTarget(room: CloudRoom, zones: DeclaredZone[]): CloudTarget {
	return cloudTargets(room, zones).canCreate ? 'new' : 'skip';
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
