import { describe, expect, it } from 'vitest';
import { flashBoard, md5, setupBoard, validNetwork, type SerialPortLike, type SetupStep } from '../src/lib/esp32.ts';

/** A board: the ROM loader at 115200 after the reset into it, and the bridge at 230400. */
class FakeBoard implements SerialPortLike {
	readable: ReadableStream<Uint8Array> | null = null;
	writable: WritableStream<Uint8Array> | null = null;
	flash = new Uint8Array(4 << 20).fill(0xff);
	chip = 0x00f01d83;
	banner = '';
	address = [192, 0, 2, 10];
	joins = true;
	wifi: Uint8Array[] = [];
	corrupt = false;
	private baud = 0;
	private loader = false;
	private rts = false;
	private out: ReadableStreamDefaultController<Uint8Array> | null = null;
	private input: number[] = [];
	private region = { at: 0, size: 0, packed: [] as number[] };
	/** The words of each begin command. */
	beginWords: number[] = [];

	async open({ baudRate }: { baudRate: number }) {
		this.baud = baudRate;
		this.stream();
		this.writable = new WritableStream({ write: (data) => this.take(data) });
	}

	private stream() {
		this.readable = new ReadableStream({ start: (c) => void (this.out = c) });
	}

	async close() {
		this.readable = this.writable = null;
	}

	async setSignals({ dataTerminalReady: dtr, requestToSend: rts }: { dataTerminalReady?: boolean; requestToSend?: boolean }) {
		if (this.rts && !rts) {
			this.loader = dtr === true;
			// The boot output at another rate breaks the stream once.
			const broken = this.out;
			this.stream();
			broken?.error(new Error('FramingError'));
		}
		this.rts = rts === true;
	}

	private async inflate(packed: number[]): Promise<Uint8Array> {
		const stream = new Blob([Uint8Array.from(packed)]).stream().pipeThrough(new DecompressionStream('deflate'));
		return new Uint8Array(await new Response(stream).arrayBuffer());
	}

	private send(data: number[]) {
		this.out?.enqueue(Uint8Array.from(data));
	}

	private async take(data: Uint8Array) {
		this.input.push(...data);
		if (this.loader && this.baud === 115200) await this.takeRom();
		else if (!this.loader && this.baud === 230400 && this.banner) this.takeBridge();
		else this.input = [];
	}

	private async takeRom() {
		for (;;) {
			const end = this.input.indexOf(0xc0, 1);
			if (end < 0) return;
			const raw = this.input.splice(0, end + 1).slice(1, -1);
			const f: number[] = [];
			for (let i = 0; i < raw.length; i++) f.push(raw[i] !== 0xdb ? raw[i]! : raw[++i] === 0xdc ? 0xc0 : 0xdb);
			const word = (i: number) => new DataView(Uint8Array.from(f).buffer).getUint32(8 + i * 4, true);
			let value = 0;
			let data: number[] = [];
			if (f[1] === 0x0a) {
				value = this.chip;
				this.send([0xc0, 0x31]); // noise that looks like the start of a frame
			}
			if (f[1] === 0x10) {
				this.region = { at: word(3), size: word(0), packed: [] };
				this.beginWords.push(((f[2]! | (f[3]! << 8)) / 4) | 0);
			}
			if (f[1] === 0x11) {
				const block = f.slice(24);
				if (block.length !== word(0) || block.reduce((x, b) => x ^ b, 0xef) !== f[4]) throw new Error('bad block');
				this.region.packed.push(...block);
			}
			if (f[1] === 0x13) {
				const plain = await this.inflate(this.region.packed);
				expect(Math.ceil(plain.length / 0x400) * 0x400).toBe(this.region.size);
				this.flash.set(plain, this.region.at);
				if (this.corrupt) this.flash[this.region.at] = 0;
				const held = this.flash.slice(word(0), word(0) + word(1));
				data = [...md5(held)].map((c) => c.charCodeAt(0));
				const text = new TextDecoder('latin1').decode(this.flash.slice(0x10000, 0x10100));
				this.banner = /CC1101BRIDGE [^\0]*/.exec(text)?.[0] ?? '';
			}
			const reply = [1, f[1]!, data.length + 4, 0, ...new Uint8Array(Uint32Array.of(value).buffer), ...data, 0, 0, 0, 0];
			this.send([0xc0, ...reply.flatMap((b) => (b === 0xc0 ? [0xdb, 0xdc] : b === 0xdb ? [0xdb, 0xdd] : [b])), 0xc0]);
		}
	}

	private takeBridge() {
		const size = (this.input[2]! << 8) | this.input[3]!;
		if (this.input.length < size + 5) return;
		const [, cmd, , , ...payload] = this.input.splice(0, size + 5).slice(0, -1);
		let data = [...this.banner].map((c) => c.charCodeAt(0));
		if (cmd === 0x13) {
			if (payload.length) this.wifi.push(Uint8Array.from(payload));
			data = [1, this.joins ? 1 : 0, ...this.address, ...Array<number>(11).fill(0)];
		}
		this.send([...'boot Z '].map((c) => c.charCodeAt(0)));
		this.send([0x5a, 0, 0, data.length, ...data]);
	}
}

function image(build: string): Uint8Array {
	const out = new Uint8Array(0x10000 + 5000).fill(0xff);
	for (let i = 0; i < 4000; i++) out[0x10400 + i] = (i * i * 31) >> 3;
	out[0x1000] = out[0x10000] = 0xe9;
	out[0x1000c] = out[0x1000d] = 0;
	out[0x9000] = 1;
	out.set(new TextEncoder().encode(`CC1101BRIDGE v2.11 (${build})\0`), 0x10020);
	return out;
}

/** The merged image of an ESP32-S3: its bootloader starts at 0, and the chip id of its header is 9. */
function imageS3(build: string): Uint8Array {
	const out = image(build);
	out.fill(0xff, 0, 0x8000);
	out[0] = 0xe9;
	out[12] = out[0x1000c] = 9;
	out.set(new TextEncoder().encode(`CC1101BRIDGE v2.11 (${build}) esp32s3\0`), 0x10020);
	return out;
}

describe('the checksum', () => {
	it('is MD5', () => {
		const known: [number, string][] = [
			[0, 'd41d8cd98f00b204e9800998ecf8427e'],
			[1, '93b885adfe0da089cdf634904fd59f71'],
			[55, '8d24280288a696559fd8d5aa1b6d8c6e'],
			[56, 'ef2c72b7254c92459e498eddd4ace573'],
			[64, 'a2fcb39a253b9b785b1f97518fa37683'],
			[5000, 'a639f24b2f2ecd1457eec6a7af942894']
		];
		for (const [size, sum] of known) {
			expect(md5(Uint8Array.from({ length: size }, (_, i) => i * 7))).toBe(sum);
		}
	});
});

describe('a network', () => {
	it('has a name and a password that the bridge takes', () => {
		expect(validNetwork({ ssid: 'home', password: 'synthetic' })).toBe(true);
		expect(validNetwork({ ssid: 'home', password: '' })).toBe(true);
		expect(validNetwork({ ssid: '', password: 'synthetic' })).toBe(false);
		expect(validNetwork({ ssid: 'home', password: 'short' })).toBe(false);
		expect(validNetwork({ ssid: 'ä'.repeat(17), password: '' })).toBe(false);
	});
});

describe('the setup of a board', () => {
	it('writes an empty board, keeps the settings area and joins the network', async () => {
		const board = new FakeBoard();
		board.flash[0x9000] = 0x42;
		const steps: SetupStep[] = [];
		const wanted = image('9.9.9');
		const asked: string[] = [];
		const link = await setupBoard({
			port: board,
			image: async (chip) => (asked.push(chip), wanted),
			build: '9.9.9',
			network: { ssid: 'home', password: 'synthetic' },
			onstep: (s) => steps.push(s)
		});
		expect(board.flash.slice(0x10000, wanted.length)).toEqual(wanted.slice(0x10000));
		expect(board.flash[0x9000]).toBe(0x42);
		expect(asked).toEqual(['esp32']);
		expect(board.beginWords.every((n) => n === 4)).toBe(true);
		expect(link?.address).toBe('192.0.2.10');
		expect(link?.key).toMatch(/^[0-9a-f]{64}$/);
		const stored = board.wifi[0]!;
		expect(new TextDecoder().decode(stored.slice(2, 6))).toBe('home');
		expect(new TextDecoder().decode(stored.slice(7, 16))).toBe('synthetic');
		expect(Array.from(stored.slice(16), (b) => b.toString(16).padStart(2, '0')).join('')).toBe(link?.key);
		expect(steps.at(-1)).toEqual({ step: 'join' });
		expect(steps).toContainEqual({ step: 'flash', percent: 100 });
		expect(board.readable).toBeNull();
	}, 20_000);

	it('writes the image of an ESP32-S3 to one', async () => {
		const board = new FakeBoard();
		board.chip = 9;
		const wanted = imageS3('9.9.9');
		const asked: string[] = [];
		await setupBoard({
			port: board,
			image: async (chip) => (asked.push(chip), wanted),
			build: '9.9.9',
			network: null,
			onstep: () => {}
		});
		expect(asked).toEqual(['esp32s3']);
		expect(board.flash[0]).toBe(0xe9);
		expect(board.flash.slice(0x10000, wanted.length)).toEqual(wanted.slice(0x10000));
		expect(board.beginWords.every((n) => n === 5)).toBe(true);
		// The image of the ESP32 does not start on it.
		await expect(flashBoard(board, async () => image('x'), () => {})).rejects.toMatchObject({ reason: 'image' });
	}, 20_000);

	it('leaves the firmware alone when the board runs it', async () => {
		const board = new FakeBoard();
		board.banner = 'CC1101BRIDGE v2.11 (9.9.9)';
		const link = await setupBoard({
			port: board,
			image: () => Promise.reject(new Error('read')),
			build: '9.9.9',
			network: null,
			onstep: () => {}
		});
		expect(link).toBeNull();
		expect(board.wifi).toEqual([]);
	});

	it('clears a network that the bridge does not join', async () => {
		const board = new FakeBoard();
		board.banner = 'CC1101BRIDGE v2.11 (9.9.9)';
		board.joins = false;
		const setup = setupBoard({
			port: board,
			image: async () => image('9.9.9'),
			build: '9.9.9',
			network: { ssid: 'home', password: 'synthetic' },
			onstep: () => {},
			joinMs: 10
		});
		await expect(setup).rejects.toMatchObject({ reason: 'noJoin' });
		expect(board.wifi.at(-1)).toEqual(Uint8Array.of(1));
	});

	it('refuses another chip, another file and a flash that lost data', async () => {
		const other = new FakeBoard();
		other.chip = 1;
		await expect(flashBoard(other, async () => image('x'), () => {})).rejects.toMatchObject({ reason: 'chip' });
		await expect(flashBoard(new FakeBoard(), async () => new Uint8Array(0x10001), () => {})).rejects.toMatchObject({ reason: 'image' });
		const bad = new FakeBoard();
		bad.corrupt = true;
		await expect(flashBoard(bad, async () => image('x'), () => {})).rejects.toMatchObject({ reason: 'verify' });
	}, 20_000);
});
