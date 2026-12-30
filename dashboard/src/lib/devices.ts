import type { Health, NodeView, ZoneKind } from './types.ts';
import { firmwareOf, type AlertKey, type ZoneModel } from './zones.ts';

export interface DeviceRow {
	short: string;
	label: string;
	serial: string;
	kind: string;
	zones: { number: number; name: string; kind: ZoneKind }[];
	batteryPct: number | null;
	batteryMV: number | null;
	lastSeenUnix: number;
	firmware: string | null;
	offline: boolean;
	/** The frames sent and acknowledged on a weak radio link. Null when the link is not weak or the daemon sends none. */
	weakLink: { tx: number; txAcked: number } | null;
	alerts: AlertKey[];
	/** With heatDemandLost: the names of the rooms whose heat demand the thermostat no longer observes. */
	lostRooms: string[];
	/** The names the daemon gives to the faults, the valve warnings and the radio link warnings of the fault word. */
	faults: string[];
	warnings: string[];
	/** Null on a device with no child lock. */
	childLock: boolean | null;
	/** The served notice of a remote change. Null on a device that has none or cannot take it now. */
	notification: boolean | null;
	canIdentify: boolean;
}

export type DeviceState =
	| { kind: 'offline' | 'ok' }
	| { kind: 'fault' | 'warning'; name: string }
	| { kind: 'alert'; alert: AlertKey }
	| { kind: 'weakLink'; tx: number; txAcked: number };

/** The one state a closed row shows: offline first, then a fault, then an alert, then a weak radio link, then a warning. */
export function deviceState(device: DeviceRow): DeviceState {
	if (device.offline) return { kind: 'offline' };
	if (device.faults.length > 0) return { kind: 'fault', name: device.faults[0]! };
	const alert = device.alerts.find((a) => a !== 'deviceOffline');
	if (alert) return { kind: 'alert', alert };
	if (device.weakLink) return { kind: 'weakLink', ...device.weakLink };
	if (device.warnings.length > 0) return { kind: 'warning', name: device.warnings[0]! };
	return { kind: 'ok' };
}

/** One row for each device the installation declares. */
export function buildDevices(nodes: NodeView[], health: Health | null, models: ZoneModel[]): DeviceRow[] {
	const nodeByShort = new Map(nodes.map((n) => [n.Short, n]));
	return (health?.devices ?? []).map((h) => {
		const node = nodeByShort.get(h.short);
		const zones = models
			.filter((m) => m.zone.members.includes(h.short))
			.map((m) => ({ number: m.zone.number, name: m.zone.name, kind: m.zone.kind }));
		const alerts: AlertKey[] = [];
		if (h.lowBattery) alerts.push('lowBattery');
		const faults = h.faults ?? [];
		// The names say more than the general text, which stays for a fault with no name.
		if (h.fault && faults.length === 0) alerts.push('deviceFault');
		if (h.offline) alerts.push('deviceOffline');
		// The daemon raises it for a wall thermostat that has no interface module id and sent no boiler report.
		if (health?.alerts?.some((a) => a.short === h.short && a.alerts.includes('setInterfaceModule'))) {
			alerts.push('setInterfaceModule');
		}
		if (health?.alerts?.some((a) => a.short === h.short && a.alerts.includes('boilerFault'))) alerts.push('boilerFault');
		// The daemon raises it while a wall thermostat no longer observes the heat demand of some rooms.
		const lost = health?.alerts?.find((a) => a.short === h.short && a.alerts.includes('heatDemandLost'));
		if (lost) alerts.push('heatDemandLost');
		const lostRooms = (lost?.zones ?? []).map((n) => models.find((m) => m.zone.number === n)?.zone.name ?? String(n));
		return {
			short: h.short,
			label: h.label || h.device,
			serial: h.device,
			kind: h.kind,
			zones,
			batteryPct: h.batteryMV > 0 ? (node?.BatteryPct ?? null) : null,
			batteryMV: h.batteryMV > 0 ? h.batteryMV : null,
			lastSeenUnix: node?.LastSeenUnix ?? 0,
			firmware: firmwareOf(node),
			offline: h.offline,
			weakLink: h.link?.weak ? { tx: h.link.tx, txAcked: h.link.txAcked } : null,
			alerts,
			lostRooms,
			faults,
			warnings: [...(h.deviceWarnings ?? []), ...(h.commsWarnings ?? [])],
			childLock: node?.ChildLock ?? null,
			notification: (h.kind === 'valve' && zones.length > 0) || h.kind === 'thermostat' ? (node?.Display?.notification ?? null) : null,
			canIdentify: (h.kind === 'valve' || h.kind === 'thermostat' || h.kind === 'sensor') && zones.length > 0
		};
	});
}
