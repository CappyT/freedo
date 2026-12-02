import type { Health } from './types.ts';

export type SerialLink = 'none' | 'ok' | 'warning';

/**
 * The serial link counts the replies of the bridge that it lost since the daemon started. Only a
 * live radio has a link, so the field is absent in the other modes. Each lost reply is a radio
 * frame that never reached the daemon, so a count above zero is a warning.
 */
export function serialLink(health: Health | null): SerialLink {
	if (health?.serialErrors === undefined) return 'none';
	return health.serialErrors > 0 ? 'warning' : 'ok';
}

/** The System card row `settings.downlink` lists the counts in the order of its label: sent, delivered, dropped. */
export function downlinkCounts(downlink: Health['downlink']): string {
	return `${downlink.sent} / ${downlink.delivered} / ${downlink.dropped}`;
}

export type RadioBanner = 'radioError' | 'bridge' | 'dryRun' | 'noRadio';

/**
 * The banners of the radio state, in the order of the page. The banner of another coordinator says
 * that freedo does not transmit, so the dry run banner stays out with it.
 */
export function radioBanners(health: Health | null): RadioBanner[] {
	if (!health) return [];
	const list: RadioBanner[] = [];
	if (health.radioError) list.push('radioError');
	if (health.bridgePresent) list.push('bridge');
	else if (health.mode === 'live' && !health.tx) list.push('dryRun');
	if (health.mode !== 'live') list.push('noRadio');
	return list;
}
