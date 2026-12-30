import { describe, expect, it } from 'vitest';
import { buildDevices, deviceState } from '../src/lib/devices.ts';
import type { Health, NodeView } from '../src/lib/types.ts';
import { buildZones } from '../src/lib/zones.ts';
import { demand, device, zone } from './fixtures.ts';

describe('device rows', () => {
	it('expose the served notification of a valve in a room and of a thermostat with a document', () => {
		const nodes = [
			{ Short: '0301', Display: { notification: false } },
			{ Short: '0201', Display: { orientation: 'horizontal', notification: true } }
		] as unknown as NodeView[];
		const health = {
			devices: [device({ short: '0301', kind: 'thermostat' }), device({ short: '0302', kind: 'thermostat' }), device()]
		} as unknown as Health;
		const rows = (models: Parameters<typeof buildDevices>[2]) => buildDevices(nodes, health, models).map((r) => r.notification);
		expect(rows([])).toEqual([false, null, null]);
		expect(rows(buildZones([zone()], [demand()], [], null, false))).toEqual([false, null, true]);
	});

	it('join the health list, the node view and the zones', () => {
		const nodes = [
			{ Short: '0201', BatteryPct: 61, LastSeenUnix: 5, ChildLock: true, Telemetry: { fw_run_version: '2.9' } }
		] as unknown as NodeView[];
		const models = buildZones([zone()], [demand()], nodes, null, false);
		const [row] = buildDevices(nodes, { devices: [device({ lowBattery: true })] } as unknown as Health, models);
		expect(row).toMatchObject({
			short: '0201',
			label: 'bath',
			zones: [{ number: 2, name: 'Bath' }],
			batteryPct: 61,
			batteryMV: 2500,
			firmware: '2.9',
			childLock: true,
			canIdentify: true,
			alerts: ['lowBattery']
		});
	});

	it('name the faults, the valve warnings and the link warnings of the fault word', () => {
		const health = {
			devices: [
				device({ deviceWarnings: ['notMounted'] }),
				device({ short: '0202', fault: true, faults: ['stall'] }),
				device({ short: '0203', fault: true }),
				device({ short: '0204', deviceWarnings: ['notMounted'], commsWarnings: ['noConfigAnswer'] })
			]
		} as unknown as Health;
		const rows = buildDevices([], health, []);
		expect(rows[0]).toMatchObject({ faults: [], warnings: ['notMounted'], alerts: [] });
		expect(rows[1]).toMatchObject({ faults: ['stall'], warnings: [], alerts: [] });
		expect(rows[2]).toMatchObject({ faults: [], alerts: ['deviceFault'] });
		expect(rows[3]).toMatchObject({ warnings: ['notMounted', 'noConfigAnswer'], alerts: [] });
	});

	it('mark the heat source that the daemon alerts for a boiler fault', () => {
		const health = {
			devices: [device({ short: '0301', kind: 'thermostat' }), device({ short: '0302', kind: 'thermostat' })],
			alerts: [{ device: 'RU1', short: '0301', label: 'Hall', alerts: ['boilerFault'], faultCodes: [10], diagnosticCode: null }]
		} as unknown as Health;
		const rows = buildDevices([], health, []);
		expect(rows[0]!.alerts).toEqual(['boilerFault']);
		expect(rows[1]!.alerts).toEqual([]);
	});

	it('mark a wall thermostat that lost the heat demand of rooms, and name them', () => {
		const health = {
			devices: [device({ short: '0301', kind: 'thermostat' }), device({ short: '0302', kind: 'thermostat' })],
			alerts: [{ device: 'RU1', short: '0301', label: 'Hall', alerts: ['lowBattery', 'heatDemandLost'], zones: [2, 7] }]
		} as unknown as Health;
		const models = buildZones([zone()], [demand()], [], null, false);
		const rows = buildDevices([], health, models);
		expect(rows[0]).toMatchObject({ alerts: ['heatDemandLost'], lostRooms: ['Bath', '7'] });
		expect(rows[1]).toMatchObject({ alerts: [], lostRooms: [] });
	});

	it('clear the lost heat demand with the entry', () => {
		const health = { devices: [device({ short: '0301', kind: 'thermostat' })], alerts: [] } as unknown as Health;
		expect(buildDevices([], health, [])[0]!.alerts).toEqual([]);
	});

	it('let a wall thermostat of a zone identify itself', () => {
		const models = buildZones([zone()], [demand()], [], null, false);
		const rows = buildDevices([], { devices: [device({ kind: 'thermostat', batteryMV: 0 })] } as unknown as Health, models);
		expect(rows[0]).toMatchObject({ canIdentify: true, childLock: null });
	});

	it('carry the counts of a weak radio link, and nothing for a good link or a daemon that sends none', () => {
		const link = { windowSec: 3600, tx: 42, txAcked: 31, weak: true };
		const health = {
			devices: [device({ link }), device({ short: '0202', link: { ...link, txAcked: 41, weak: false } }), device({ short: '0203' })]
		} as unknown as Health;
		const rows = buildDevices([], health, []);
		expect(rows.map((r) => r.weakLink)).toEqual([{ tx: 42, txAcked: 31 }, null, null]);
		expect(rows.map((r) => deviceState(r).kind)).toEqual(['weakLink', 'ok', 'ok']);
		expect(deviceState(rows[0]!)).toEqual({ kind: 'weakLink', tx: 42, txAcked: 31 });
	});

	it('show a weak radio link after offline, a fault and an alert, and before a warning', () => {
		const link = { windowSec: 3600, tx: 42, txAcked: 31, weak: true };
		const state = (over: Parameters<typeof device>[0]) =>
			deviceState(buildDevices([], { devices: [device({ link, ...over })] } as unknown as Health, [])[0]!);
		expect(state({ offline: true })).toEqual({ kind: 'offline' });
		expect(state({ fault: true, faults: ['stall'] })).toEqual({ kind: 'fault', name: 'stall' });
		expect(state({ lowBattery: true, deviceWarnings: ['notMounted'] })).toEqual({ kind: 'alert', alert: 'lowBattery' });
		expect(state({ deviceWarnings: ['notMounted'] }).kind).toBe('weakLink');
	});

	it('show the first alert, then the first warning, on a good link', () => {
		const state = (over: Parameters<typeof device>[0]) =>
			deviceState(buildDevices([], { devices: [device(over)] } as unknown as Health, [])[0]!);
		expect(state({ lowBattery: true, deviceWarnings: ['notMounted'] })).toEqual({ kind: 'alert', alert: 'lowBattery' });
		expect(state({ deviceWarnings: ['notMounted'], commsWarnings: ['noConfigAnswer'] })).toEqual({ kind: 'warning', name: 'notMounted' });
	});

	it('leave out what a device cannot do', () => {
		const rows = buildDevices([], { devices: [device({ kind: 'thermostat', batteryMV: 0 })] } as unknown as Health, []);
		expect(rows[0]).toMatchObject({ batteryMV: null, batteryPct: null, childLock: null, canIdentify: false, firmware: null });
	});
});
