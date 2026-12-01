import { describe, expect, it } from 'vitest';
import { parseOffset } from '../src/lib/roomoptions.ts';
import { flipSignNumber, flipSignText } from '../src/lib/sign.ts';

describe('flipSignText', () => {
	it('keeps an empty value empty', () => {
		expect(flipSignText('')).toBe('');
		expect(flipSignText('  ')).toBe('  ');
	});
	it('keeps zero as it is', () => {
		expect(flipSignText('0')).toBe('0');
		expect(flipSignText('0,0')).toBe('0,0');
		expect(flipSignText('-0')).toBe('0');
	});
	it('flips the sign and keeps the decimal separator', () => {
		expect(flipSignText('2.5')).toBe('-2.5');
		expect(flipSignText('2,5')).toBe('-2,5');
		expect(flipSignText('-1,5')).toBe('1,5');
		expect(flipSignText(' 3 ')).toBe('-3');
	});
	it('flips back to the same text', () => {
		expect(flipSignText(flipSignText('1,25'))).toBe('1,25');
	});
	it('gives a text that the offset parser accepts', () => {
		expect(parseOffset(flipSignText('1,5'))).toBe(-1.5);
		expect(parseOffset(flipSignText('-1,5'))).toBe(1.5);
	});
});

describe('flipSignNumber', () => {
	it('flips a number', () => {
		expect(flipSignNumber(-7)).toBe(7);
		expect(flipSignNumber(12.5)).toBe(-12.5);
	});
	it('keeps zero, null and undefined', () => {
		expect(flipSignNumber(0)).toBe(0);
		expect(flipSignNumber(null)).toBeNull();
		expect(flipSignNumber(undefined)).toBeUndefined();
	});
});
