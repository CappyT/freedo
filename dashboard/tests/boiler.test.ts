import { describe, expect, it } from 'vitest';
import { boilerDataStale, boilerFaultAlert, boilerFaultLine, boilerFaults, burnerHours, burnerState, canSetFlow, flowDrivers, flowInRange, outsideTemp, reportUnix } from '../src/lib/boiler.ts';
import type { Boiler, FlowCircuit } from '../src/lib/types.ts';

describe('flow limit drivers', () => {
	const circuit = (over: Partial<FlowCircuit> = {}): FlowCircuit => ({
		id: 1,
		curve: false,
		defaultCurve: false,
		adapt: false,
		computedC: null,
		servedC: 55,
		minC: 30,
		maxC: 75,
		changedAt: null,
		fetched: true,
		adaptedC: null,
		adaptReason: null,
		reductionC: null,
		...over
	});

	it('is manual when nothing else sets it', () => {
		expect(flowDrivers(circuit())).toEqual(['manual']);
		expect(canSetFlow(circuit())).toBe(true);
	});

	it('names the curve, the default curve and the adaptation, and refuses a manual value', () => {
		expect(flowDrivers(circuit({ curve: true }))).toEqual(['curve']);
		expect(flowDrivers(circuit({ defaultCurve: true }))).toEqual(['defaultCurve']);
		expect(flowDrivers(circuit({ adapt: true }))).toEqual(['adapt']);
		expect(flowDrivers(circuit({ curve: true, adapt: true }))).toEqual(['curve', 'adapt']);
		for (const over of [{ curve: true }, { defaultCurve: true }, { adapt: true }]) {
			expect(canSetFlow(circuit(over))).toBe(false);
		}
	});

	it('keeps a manual value inside the bounds of the circuit', () => {
		const c = circuit({ minC: 30, maxC: 70 });
		expect(flowInRange(c, 30)).toBe(true);
		expect(flowInRange(c, 70)).toBe(true);
		expect(flowInRange(c, 29)).toBe(false);
		expect(flowInRange(c, 71)).toBe(false);
		expect(flowInRange(c, Number.NaN)).toBe(false);
		expect(flowInRange(c, 45.5)).toBe(false);
	});

	it('shows burner minutes as hours', () => {
		expect(burnerHours(90)).toBe(1.5);
		expect(burnerHours(null)).toBeNull();
	});
});

describe('the burner state', () => {
	const boiler = (flag: number | null | undefined, active: boolean, present = true) => ({
		Present: present,
		Active: active,
		Mon: flag === undefined ? null : { flame_on: flag }
	});

	it('follows the burner flag of the boiler', () => {
		expect(burnerState(boiler(1, true))).toBe('on');
		expect(burnerState(boiler(0, false))).toBe('off');
	});

	it('is on for hot water, while the heating circuit does not call for heat', () => {
		// The values of a plant that heats hot water: Active true, HeatActive false.
		expect(burnerState({ ...boiler(1, true), HeatActive: false } as Parameters<typeof burnerState>[0])).toBe('on');
	});

	it('is unknown while the boiler reports no flag or has not reported', () => {
		expect(burnerState(boiler(undefined, false))).toBe('unknown');
		expect(burnerState(boiler(null, false))).toBe('unknown');
		expect(burnerState({ Present: true, Active: false })).toBe('unknown');
		expect(burnerState(boiler(1, true, false))).toBe('unknown');
	});
});

describe('the fault of the boiler', () => {
	it('is unknown before the boiler view and before the first fault report', () => {
		expect(boilerFaults(null)).toEqual({ state: 'unknown', codes: [] });
		expect(boilerFaults({ Fault: null, FaultCodes: null })).toEqual({ state: 'unknown', codes: [] });
	});

	it('is none after a report with no fault', () => {
		expect(boilerFaults({ Fault: false, FaultCodes: [] })).toEqual({ state: 'none', codes: [] });
	});

	it('lists the numbers the boiler reports, with no meaning added', () => {
		expect(boilerFaults({ Fault: true, FaultCodes: [133, 28] })).toEqual({ state: 'fault', codes: [133, 28] });
	});

	it('is a fault without a code when the boiler names none', () => {
		expect(boilerFaults({ Fault: true, FaultCodes: [] })).toEqual({ state: 'fault', codes: [] });
	});
});

describe('the boiler fault alert of the boiler view', () => {
	it('is null while the boiler holds no fault or has not reported', () => {
		expect(boilerFaultAlert(null)).toBeNull();
		expect(boilerFaultAlert({ Fault: null, FaultCodes: null, DiagnosticCode: null })).toBeNull();
		expect(boilerFaultAlert({ Fault: false, FaultCodes: [], DiagnosticCode: 1234 })).toBeNull();
	});

	it('carries the fault codes and the diagnostic code', () => {
		expect(boilerFaultAlert({ Fault: true, FaultCodes: [10], DiagnosticCode: 1234 })).toEqual({ codes: [10], diagnosticCode: 1234 });
	});

	it('is a fault with no code when the report names none', () => {
		expect(boilerFaultAlert({ Fault: true, FaultCodes: [], DiagnosticCode: null })).toEqual({ codes: [], diagnosticCode: null });
	});
});

describe('the stale boiler data flag of the boiler view', () => {
	it('is the flag the daemon sets', () => {
		expect(boilerDataStale(null)).toBe(false);
		expect(boilerDataStale({ DataStale: false })).toBe(false);
		expect(boilerDataStale({ DataStale: true })).toBe(true);
	});
});

describe('the boiler fault line', () => {
	const diagnostic = (code: number) => `diagnostic code ${code}`;

	it('names the codes and the diagnostic code', () => {
		expect(boilerFaultLine({ codes: [10, 12], diagnosticCode: 1234 }, 'Boiler fault', diagnostic)).toBe('Boiler fault: 10, 12 (diagnostic code 1234)');
	});

	it('names a fault with no code and no diagnostic code', () => {
		expect(boilerFaultLine({ codes: [], diagnosticCode: null }, 'Boiler fault', diagnostic)).toBe('Boiler fault');
	});
});

describe('the outdoor temperature', () => {
	const boiler = (OutsideC: number | null, outdoor: Boiler['flowLimit']['outdoor']) =>
		({ OutsideC, flowLimit: { outdoor } }) as Pick<Boiler, 'OutsideC' | 'flowLimit'>;

	it('takes the sensor of the boiler first', () => {
		expect(outsideTemp(boiler(8.5, { tempC: 24.7, ageSec: 60, stale: false }))).toBe(8.5);
	});

	it('takes the fresh reading from Home Assistant when the boiler has no sensor', () => {
		expect(outsideTemp(boiler(null, { tempC: 24.7, ageSec: 60, stale: false }))).toBe(24.7);
	});

	it('is unknown with a stale reading or none', () => {
		expect(outsideTemp(boiler(null, { tempC: 24.7, ageSec: 7200, stale: true }))).toBeNull();
		expect(outsideTemp(boiler(null, null))).toBeNull();
	});
});

describe('the age of the boiler data', () => {
	const boiler = (over: Partial<Boiler>) => over as Boiler;

	it('reads the time of a report', () => {
		const b = boiler({ ReportAt: '2026-01-02T03:04:05Z', CircuitDemandAt: '2026-01-02T01:04:05Z' });
		expect(reportUnix(b.ReportAt)).toBe(Date.UTC(2026, 0, 2, 3, 4, 5) / 1000);
		expect(reportUnix(b.CircuitDemandAt)).toBe(Date.UTC(2026, 0, 2, 1, 4, 5) / 1000);
	});

	it('is absent before a report, where the daemon sends null', () => {
		const b = boiler({ ReportAt: null, CircuitDemandAt: null });
		expect(reportUnix(b.ReportAt)).toBeNull();
		expect(reportUnix(b.CircuitDemandAt)).toBeNull();
	});

	it('is absent with an older daemon, which sends no field', () => {
		const b = boiler({});
		expect(reportUnix(b.ReportAt)).toBeNull();
		expect(reportUnix(b.CircuitDemandAt)).toBeNull();
	});

	it('is absent for a text that is no time', () => {
		expect(reportUnix('soon')).toBeNull();
	});
});
