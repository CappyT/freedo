import { describe, expect, it } from 'vitest';
import { downlinkCounts, radioBanners, serialLink } from '../src/lib/health.ts';
import type { Health } from '../src/lib/types.ts';

const health = (over: Partial<Health>) => ({ ok: true, mode: 'live', ...over }) as Health;

describe('serial link state', () => {
	it('is absent without a live radio, where the daemon omits the field', () => {
		expect(serialLink(null)).toBe('none');
		expect(serialLink(health({ mode: 'mock' }))).toBe('none');
	});

	it('is fine at zero lost replies', () => {
		expect(serialLink(health({ serialErrors: 0 }))).toBe('ok');
	});

	it('warns from the first lost reply', () => {
		expect(serialLink(health({ serialErrors: 1 }))).toBe('warning');
		expect(serialLink(health({ serialErrors: 4096 }))).toBe('warning');
	});
});

describe('radio banners', () => {
	it('say the dry run while no other coordinator is on air', () => {
		expect(radioBanners(health({ tx: false, bridgePresent: false }))).toEqual(['dryRun']);
	});

	it('say only the other coordinator while one is on air', () => {
		expect(radioBanners(health({ tx: false, bridgePresent: true }))).toEqual(['bridge']);
		expect(radioBanners(health({ tx: true, bridgePresent: true }))).toEqual(['bridge']);
	});

	it('are none for a radio that transmits, and none before the first answer', () => {
		expect(radioBanners(health({ tx: true, bridgePresent: false }))).toEqual([]);
		expect(radioBanners(null)).toEqual([]);
	});

	it('keep the radio error first and the missing radio last', () => {
		expect(radioBanners(health({ tx: false, bridgePresent: true, radioError: 'timeout' }))).toEqual(['radioError', 'bridge']);
		expect(radioBanners(health({ mode: 'mock', tx: false, bridgePresent: false }))).toEqual(['noRadio']);
	});
});
