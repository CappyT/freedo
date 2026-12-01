/** Flip the sign of a number typed as text. Empty, blank and zero stay as they are. The decimal separator stays. */
export function flipSignText(text: string): string {
	const clean = text.trim();
	if (clean === '') return text;
	if (clean.startsWith('-')) return clean.slice(1);
	if (Number(clean.replace(',', '.')) === 0) return text;
	return `-${clean}`;
}

/** Flip the sign of a number field. A field with no number stays as it is. */
export function flipSignNumber<T extends number | null | undefined>(value: T): T {
	if (typeof value !== 'number' || value === 0) return value;
	return -value as T;
}
