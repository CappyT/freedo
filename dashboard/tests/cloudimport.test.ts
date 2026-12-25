import { describe, expect, it } from 'vitest';
import { clash, cloudTargets, cloudWeek, defaultTarget, roomChange, selection, type CloudBlock, type CloudRoom } from '../src/lib/cloudimport.ts';
import { fromPrograms, type Day } from '../src/lib/schedule.ts';
import type { InstallZone } from '../src/lib/types.ts';

const zone = (number: number, name: string, kind: 'heating' | 'hotwater' = 'heating') =>
	({
		number,
		name,
		kind,
		members: [],
		open_window_detection: true,
		open_window_duration_sec: 900,
		early_start: false,
		device_overlay_end: 'until_next',
		device_overlay_end_sec: null,
		away_temperature_c: null
	}) as unknown as InstallZone;
const room = (id: number, name: string, type: CloudRoom['type'] = 'HEATING'): CloudRoom => ({ id, name, type, blocks: [] });

describe('the rooms of the tado cloud', () => {
	const zones = [zone(1, 'Study'), zone(2, 'Hall')];

	it('go into new rooms, or into the room with the same name', () => {
		expect(defaultTarget(room(5, 'Lounge'), zones)).toBe('new');
		expect(defaultTarget(room(5, ' study'), zones)).toBe(1);
		expect(cloudTargets(room(5, 'Study'), zones).canCreate).toBe(false);
	});

	it('keep the hot water apart', () => {
		const water = room(0, 'Water', 'HOT_WATER');
		expect(cloudTargets(water, zones)).toEqual({ rooms: [], canCreate: true });
		expect(defaultTarget(water, [...zones, zone(3, 'Boiler', 'hotwater')])).toBe(3);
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

describe('what the import changes', () => {
	const block = (day_type: string, start: string, temperature_c: number | null): CloudBlock => ({ day_type, start, temperature_c });
	const blocks = [
		block('SUNDAY', '08:00', 20),
		block('SUNDAY', '00:00', null),
		block('MONDAY_TO_FRIDAY', '00:00', 17),
		block('MONDAY_TO_FRIDAY', '06:30', 20.5),
		block('SATURDAY', '00:00', null),
		block('SATURDAY', '08:00', 20)
	];
	const program = (days: Day[], ...entries: [number, number, boolean][]) => ({
		days,
		mask: 0,
		entries: entries.map(([minute, setpoint_c, enabled]) => ({ minute, setpoint_c, enabled }))
	});
	// The daemon holds the same week with a program for each day type and 5 C in a block that is off.
	const held = fromPrograms([
		program(['mon', 'tue', 'wed', 'thu', 'fri'], [0, 17, true], [390, 20.5, true]),
		program(['sat'], [0, 5, false], [480, 20, true]),
		program(['sun'], [0, 5, false], [480, 20, true])
	]);
	const study = zone(1, 'Study');

	it('puts the days with the same blocks into one group, in the order of the week', () => {
		const week = cloudWeek({ ...room(5, 'Study'), blocks });
		expect(week.map((g) => g.days)).toEqual([
			['mon', 'tue', 'wed', 'thu', 'fri'],
			['sat', 'sun']
		]);
		expect(week[1]!.blocks.map((b) => [b.minute, b.enabled])).toEqual([
			[0, false],
			[480, true]
		]);
	});

	it('is nothing for a room that holds the same', () => {
		const same: CloudRoom = {
			...room(5, 'Study'),
			blocks,
			open_window: { enabled: true, duration_sec: 900 },
			early_start: false,
			device_overlay_end: { type: 'TADO_MODE', duration_sec: 0 },
			away_temperature_c: 5
		};
		expect(roomChange(same, study, held)).toEqual({ week: null, settings: [], same: true });
		// A new room is never the same, and a room with no schedule gets the one of the cloud.
		expect(roomChange(same).same).toBe(false);
		expect(roomChange(same, study, null).week).not.toBeNull();
	});

	it('names each setting with its value before and after', () => {
		const other: CloudRoom = {
			...room(5, 'Study'),
			open_window: { enabled: false, duration_sec: 900 },
			early_start: true,
			device_overlay_end: { type: 'TIMER', duration_sec: 3600 },
			away_temperature_c: 15
		};
		expect(roomChange(other, study, held)).toEqual({
			week: null,
			same: false,
			settings: [
				{ before: { key: 'window', sec: 900 }, after: { key: 'window', sec: 0 } },
				{ before: { key: 'earlyStart', on: false }, after: { key: 'earlyStart', on: true } },
				{ before: { key: 'endRule', rule: 'until_next', sec: 0 }, after: { key: 'endRule', rule: 'timer', sec: 3600 } },
				{ before: { key: 'away', c: 5 }, after: { key: 'away', c: 15 } }
			]
		});
		expect(roomChange(other).settings.every((s) => s.before === null)).toBe(true);
	});

	it('is the schedule alone for the hot water', () => {
		const water: CloudRoom = { ...room(0, 'Water', 'HOT_WATER'), blocks, early_start: true };
		expect(roomChange(water, zone(3, 'Boiler', 'hotwater'), held)).toEqual({ week: null, settings: [], same: true });
	});
});
