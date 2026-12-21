import { describe, expect, it } from 'vitest';
import { clash, cloudTargets, defaultTarget, selection, type CloudRoom } from '../src/lib/cloudimport.ts';
import type { DeclaredZone } from '../src/lib/types.ts';

const zone = (number: number, name: string, kind: 'heating' | 'hotwater' = 'heating') =>
	({ number, name, kind, members: [] }) as unknown as DeclaredZone;
const room = (id: number, name: string, type: CloudRoom['type'] = 'HEATING'): CloudRoom => ({ id, name, type, blocks: [] });

describe('the rooms of the tado cloud', () => {
	const zones = [zone(1, 'Study'), zone(2, 'Hall')];

	it('go into new rooms, and a room that exists stays until the user decides', () => {
		expect(defaultTarget(room(5, 'Lounge'), zones)).toBe('new');
		expect(defaultTarget(room(5, ' study'), zones)).toBe('skip');
		expect(cloudTargets(room(5, 'Study'), zones).canCreate).toBe(false);
	});

	it('keep the hot water apart', () => {
		const water = room(0, 'Water', 'HOT_WATER');
		expect(cloudTargets(water, zones)).toEqual({ rooms: [], canCreate: true });
		expect(defaultTarget(water, [...zones, zone(3, 'Boiler', 'hotwater')])).toBe('skip');
	});

	it('carry the number of the room that takes them', () => {
		const snapshot = { timezone: 'Europe/Rome', zones: [room(5, 'Lounge'), room(6, 'Office'), room(7, 'Attic')] };
		const sent = selection(snapshot, ['new', 1, 'skip']);
		expect(sent.timezone).toBe('Europe/Rome');
		expect(sent.zones.map((z) => [z.name, z.number])).toEqual([
			['Lounge', undefined],
			['Office', 1]
		]);
	});

	it('do not share a room', () => {
		expect(clash(['new', 'new', 'skip', 1, 2])).toBe(false);
		expect(clash([1, 'skip', 1])).toBe(true);
	});
});
