/**
 * Writes the bridge firmware to an ESP32 at a USB port of this computer, and gives the bridge its
 * Wi-Fi network. It speaks the serial protocol of the ROM loader (esptool) and then the one of the
 * bridge (firmware/cc1101_bridge). cc1101/rom.go does the same for a board at the host of the daemon.
 */

/** The part of a Web Serial port that the installation uses. */
export interface SerialPortLike {
	open(options: { baudRate: number; bufferSize?: number }): Promise<void>;
	close(): Promise<void>;
	setSignals(signals: { dataTerminalReady?: boolean; requestToSend?: boolean }): Promise<void>;
	readonly readable: ReadableStream<Uint8Array> | null;
	readonly writable: WritableStream<Uint8Array> | null;
}

/** A failure of the installation that the page explains. */
export type Esp32Failure = 'silent' | 'chip' | 'image' | 'verify' | 'noStart' | 'noJoin' | 'refused';

export class Esp32Error extends Error {
	readonly reason: Esp32Failure;

	constructor(reason: Esp32Failure, detail?: string) {
		super(detail ?? reason);
		this.name = 'Esp32Error';
		this.reason = reason;
	}
}

const ROM_BAUD = 115200;
const BRIDGE_BAUD = 230400;
const BLOCK = 0x400;
const APP_AT = 0x10000;
const IMAGE_MAGIC = 0xe9;
/** The ROM holds a word at this address that names the chip. */
const CHIP_REG = 0x40001000;

/** The chips that the bridge firmware runs on, as the daemon names them. */
export type Esp32Chip = 'esp32' | 'esp32s3';

/**
 * The word of the ROM of each chip, where its bootloader starts, and whether its ROM loader takes the
 * flag for an encrypted write as a fifth word of the begin command.
 */
const CHIPS: { chip: Esp32Chip; word: number; bootAt: number; encrypted: boolean }[] = [
	{ chip: 'esp32', word: 0x00f01d83, bootAt: 0x1000, encrypted: false },
	{ chip: 'esp32s3', word: 0x00000009, bootAt: 0, encrypted: true }
];

const ROM = { sync: 0x08, readReg: 0x0a, spiParams: 0x0b, spiAttach: 0x0d, deflBegin: 0x10, deflData: 0x11, md5: 0x13 } as const;
const PING = 0x01;
const WIFI = 0x13;
const BANNER = 'CC1101BRIDGE ';

const pause = (ms: number) => new Promise<void>((done) => setTimeout(done, ms));

function concat(...parts: ArrayLike<number>[]): Uint8Array<ArrayBuffer> {
	const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
	let at = 0;
	for (const p of parts) {
		out.set(p, at);
		at += p.length;
	}
	return out;
}

function words(...values: number[]): Uint8Array<ArrayBuffer> {
	const out = new Uint8Array(values.length * 4);
	const view = new DataView(out.buffer);
	values.forEach((v, i) => view.setUint32(i * 4, v, true));
	return out;
}

const hex = (bytes: Uint8Array) => Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');

/** The browser has no MD5, and the ROM loader has no other checksum. */
export function md5(data: Uint8Array): string {
	const size = data.length;
	const padded = new Uint8Array(((size + 8) >> 6) * 64 + 64);
	padded.set(data);
	padded[size] = 0x80;
	const view = new DataView(padded.buffer);
	view.setUint32(padded.length - 8, (size << 3) >>> 0, true);
	view.setUint32(padded.length - 4, Math.floor(size / 2 ** 29), true);
	const shifts = [7, 12, 17, 22, 5, 9, 14, 20, 4, 11, 16, 23, 6, 10, 15, 21];
	const sines = Array.from({ length: 64 }, (_, i) => Math.floor(Math.abs(Math.sin(i + 1)) * 2 ** 32) | 0);
	let [a0, b0, c0, d0] = [0x67452301, 0xefcdab89 | 0, 0x98badcfe | 0, 0x10325476];
	for (let at = 0; at < padded.length; at += 64) {
		let [a, b, c, d] = [a0, b0, c0, d0];
		for (let i = 0; i < 64; i++) {
			const round = i >> 4;
			const f = [(b & c) | (~b & d), (d & b) | (~d & c), b ^ c ^ d, c ^ (b | ~d)][round]!;
			const g = [i, 5 * i + 1, 3 * i + 5, 7 * i][round]! & 15;
			const sum = (a + f + sines[i]! + view.getInt32(at + g * 4, true)) | 0;
			const s = shifts[round * 4 + (i & 3)]!;
			[a, d, c, b] = [d, c, b, (b + ((sum << s) | (sum >>> (32 - s)))) | 0];
		}
		[a0, b0, c0, d0] = [(a0 + a) | 0, (b0 + b) | 0, (c0 + c) | 0, (d0 + d) | 0];
	}
	const out = new Uint8Array(16);
	[a0, b0, c0, d0].forEach((v, i) => new DataView(out.buffer).setInt32(i * 4, v, true));
	return hex(out);
}

async function deflate(data: Uint8Array<ArrayBuffer>): Promise<Uint8Array> {
	const stream = new Blob([data]).stream().pipeThrough(new CompressionStream('deflate'));
	return new Uint8Array(await new Response(stream).arrayBuffer());
}

/** One open of the port: the input of a background reader, and the writes. */
class Line {
	input: Uint8Array = new Uint8Array(0);
	private reader: ReadableStreamDefaultReader<Uint8Array> | null = null;
	private readonly writer: WritableStreamDefaultWriter<Uint8Array>;
	private readonly port: SerialPortLike;
	private readonly pump: Promise<void>;
	private ended = false;
	private wake: () => void = () => {};

	private constructor(port: SerialPortLike) {
		this.port = port;
		this.writer = port.writable!.getWriter();
		this.pump = this.read();
	}

	static async open(port: SerialPortLike, baudRate: number): Promise<Line> {
		await port.open({ baudRate, bufferSize: 16384 });
		return new Line(port);
	}

	/** A break or a frame error, as from a board that starts at another rate, ends the stream, and the port gives a new one. */
	private async read() {
		while (this.port.readable && !this.ended) {
			const reader = this.port.readable.getReader();
			this.reader = reader;
			try {
				for (;;) {
					const { value, done } = await reader.read();
					if (done) {
						this.ended = true;
						break;
					}
					this.input = concat(this.input, value);
					this.wake();
				}
			} catch {
				// The next round gets the new stream, or none when the board left.
			} finally {
				reader.releaseLock();
			}
		}
		this.ended = true;
		this.wake();
	}

	/** Waits for a part of the input. take removes what it read, and gives undefined while it needs more. */
	async wait<T>(take: () => T | undefined, ms: number): Promise<T | undefined> {
		const end = Date.now() + ms;
		for (;;) {
			const got = take();
			const left = end - Date.now();
			if (got !== undefined || left <= 0 || this.ended) return got;
			await new Promise<void>((done) => {
				const timer = setTimeout(done, left);
				this.wake = () => {
					clearTimeout(timer);
					done();
				};
			});
		}
	}

	write(data: Uint8Array): Promise<void> {
		return this.writer.write(data);
	}

	/** The auto-reset circuit of the board drives EN from RTS and IO0 from DTR. */
	signals(dtr: boolean, rts: boolean): Promise<void> {
		return this.port.setSignals({ dataTerminalReady: dtr, requestToSend: rts });
	}

	async reset() {
		await this.signals(false, true);
		await pause(100);
		await this.signals(false, false);
	}

	async close() {
		this.ended = true;
		await this.reader?.cancel().catch(() => {});
		await this.pump;
		await this.writer.close().catch(() => {});
		this.writer.releaseLock();
		await this.port.close();
	}
}

const END = 0xc0;
const ESC = 0xdb;

function slip(data: Uint8Array): Uint8Array {
	const out = [END];
	for (const b of data) {
		if (b === END) out.push(ESC, 0xdc);
		else if (b === ESC) out.push(ESC, 0xdd);
		else out.push(b);
	}
	out.push(END);
	return Uint8Array.from(out);
}

function unslip(data: Uint8Array): Uint8Array {
	const out: number[] = [];
	for (let i = 0; i < data.length; i++) {
		const b = data[i]!;
		out.push(b !== ESC ? b : data[++i] === 0xdc ? END : ESC);
	}
	return Uint8Array.from(out);
}

class RomLoader {
	private readonly line: Line;

	constructor(line: Line) {
		this.line = line;
	}

	private frame(): Uint8Array | undefined {
		const line = this.line;
		for (;;) {
			const start = line.input.indexOf(END);
			if (start < 0) return undefined;
			const end = line.input.indexOf(END, start + 1);
			if (end < 0) return undefined;
			const raw = line.input.slice(start + 1, end);
			// The second end stays: it is the start of the next frame when the first one was noise.
			line.input = line.input.slice(end);
			if (raw.length > 0) return unslip(raw);
		}
	}

	private answer(op: number, ms: number): Promise<Uint8Array | undefined> {
		return this.line.wait(() => {
			for (let f = this.frame(); f; f = this.frame()) {
				if (f.length >= 12 && f[0] === 1 && f[1] === op) return f;
			}
			return undefined;
		}, ms);
	}

	/** Sends one command. The last 4 bytes of a reply are the status. */
	private async command(op: number, data: Uint8Array, ms: number, sum = 0): Promise<{ value: number; data: Uint8Array }> {
		await this.line.write(slip(concat([0, op, data.length & 255, data.length >> 8], words(sum), data)));
		const f = await this.answer(op, ms);
		if (!f) throw new Esp32Error('silent', 'the loader does not answer');
		const status = f.slice(-4);
		if (status[0] !== 0) throw new Esp32Error('refused', `the loader refused command ${op}: error ${status[1]}`);
		return { value: new DataView(f.buffer).getUint32(4, true), data: f.slice(8, -4) };
	}

	/** Starts the ROM loader: the chip reads IO0 low when EN rises. */
	async enter() {
		for (let attempt = 0; attempt < 4; attempt++) {
			await this.line.signals(false, true);
			await pause(100);
			await this.line.signals(true, false);
			// A large capacitor on EN needs the longer wait of every second try.
			await pause(attempt % 2 ? 550 : 50);
			await this.line.signals(false, false);
			this.line.input = new Uint8Array(0);
			for (let i = 0; i < 5; i++) {
				try {
					await this.command(ROM.sync, concat([7, 7, 0x12, 0x20], new Uint8Array(32).fill(0x55)), 150);
				} catch {
					continue;
				}
				// The loader answers a SYNC eight times.
				while (await this.answer(ROM.sync, 100));
				return;
			}
		}
		throw new Esp32Error('silent');
	}

	private encrypted = false;

	/** Reads the chip and prepares the flash. */
	async setup(): Promise<(typeof CHIPS)[number]> {
		const word = await this.command(ROM.readReg, words(CHIP_REG), 3000);
		const chip = CHIPS.find((c) => c.word === word.value);
		if (!chip) throw new Esp32Error('chip');
		this.encrypted = chip.encrypted;
		await this.command(ROM.spiAttach, words(0, 0), 3000);
		await this.command(ROM.spiParams, words(0, 4 << 20, 0x10000, 0x1000, 0x100, 0xffff), 3000);
		return chip;
	}

	async write(part: Part, progress: (blocks: number) => void) {
		const size = part.data.length;
		const blocks = Math.ceil(part.packed.length / BLOCK);
		const begin = [Math.ceil(size / BLOCK) * BLOCK, blocks, BLOCK, part.at];
		await this.command(ROM.deflBegin, words(...(this.encrypted ? [...begin, 0] : begin)), 30_000);
		for (let seq = 0; seq < blocks; seq++) {
			const block = part.packed.slice(seq * BLOCK, (seq + 1) * BLOCK);
			const sum = block.reduce((x, b) => x ^ b, 0xef);
			await this.command(ROM.deflData, concat(words(block.length, seq, 0, 0), block), 15_000, sum);
			progress(1);
		}
		const { data } = await this.command(ROM.md5, words(part.at, size, 0, 0), 30_000);
		if (new TextDecoder().decode(data).toLowerCase() !== md5(part.data)) throw new Esp32Error('verify');
	}
}

interface Part {
	at: number;
	data: Uint8Array<ArrayBuffer>;
	packed: Uint8Array;
}

/** The chip id of the header of an image at an offset. */
const imageChip = (image: Uint8Array, at: number) => (image[at + 12] ?? 0) | ((image[at + 13] ?? 0) << 8);
const CHIP_IDS: Record<Esp32Chip, number> = { esp32: 0, esp32s3: 9 };

/**
 * The parts of a merged image for a chip. The stored settings of the bridge are at 0x9000, between the
 * partition table and the boot selection, and no part covers them.
 */
async function parts(image: Uint8Array, chip: (typeof CHIPS)[number]): Promise<Part[]> {
	const boot = chip.bootAt;
	if (image.length <= APP_AT || image[boot] !== IMAGE_MAGIC || image[APP_AT] !== IMAGE_MAGIC) throw new Esp32Error('image');
	// The image of another chip does not start on this one.
	if (imageChip(image, APP_AT) !== CHIP_IDS[chip.chip]) throw new Esp32Error('image');
	const ranges: [number, number][] = [
		[boot, 0x8000],
		[0x8000, 0x9000],
		[0xe000, APP_AT],
		[APP_AT, image.length]
	];
	return Promise.all(
		ranges.map(async ([at, end]) => {
			const data = new Uint8Array(image.slice(at, end));
			return { at, data, packed: await deflate(data) };
		})
	);
}

/**
 * Writes the merged image of the chip of the board to it, whatever runs on it, and starts it. image reads
 * the image for the chip that the ROM loader names. progress gets the percent.
 */
export async function flashBoard(
	port: SerialPortLike,
	image: (chip: Esp32Chip) => Promise<Uint8Array>,
	progress: (percent: number) => void
): Promise<void> {
	const line = await Line.open(port, ROM_BAUD);
	try {
		const rom = new RomLoader(line);
		await rom.enter();
		const chip = await rom.setup();
		const all = await parts(await image(chip.chip), chip);
		const total = all.reduce((n, p) => n + Math.ceil(p.packed.length / BLOCK), 0);
		let done = 0;
		for (const part of all) {
			await rom.write(part, (n) => progress(Math.floor(((done += n) * 100) / total)));
		}
	} finally {
		// The board starts what it holds, also after a failure.
		await line.reset().catch(() => {});
		await line.close().catch(() => {});
	}
}

/** CRC-8 with polynomial 0x07, over the bytes of a request after the magic. */
function crc8(data: Uint8Array): number {
	let crc = 0;
	for (const b of data) {
		crc ^= b;
		for (let i = 0; i < 8; i++) crc = crc & 0x80 ? ((crc << 1) ^ 0x07) & 255 : crc << 1;
	}
	return crc;
}

/** The protocol of the bridge, for its banner and its network settings. */
class Bridge {
	private readonly line: Line;

	constructor(line: Line) {
		this.line = line;
	}

	/** Sends one request and finds the reply that fits in the input, which can hold boot output. */
	private async request(cmd: number, payload: Uint8Array, fits: (data: Uint8Array) => boolean, ms: number) {
		const body = concat([cmd, payload.length >> 8, payload.length & 255], payload);
		this.line.input = new Uint8Array(0);
		await this.line.write(concat([0xa5], body, [crc8(body)]));
		return this.line.wait(() => {
			const input = this.line.input;
			for (let at = input.indexOf(0x5a); at >= 0; at = input.indexOf(0x5a, at + 1)) {
				const size = ((input[at + 2] ?? 0) << 8) | (input[at + 3] ?? 0);
				const data = input.slice(at + 4, at + 4 + size);
				if (input.length >= at + 4 + size && fits(data)) return { status: input[at + 1]!, data };
			}
			return undefined;
		}, ms);
	}

	/** Waits until the bridge answers and gives its banner. */
	async banner(ms: number): Promise<string | null> {
		for (const end = Date.now() + ms; Date.now() < end; ) {
			const text = new TextDecoder();
			const r = await this.request(PING, new Uint8Array(0), (d) => text.decode(d).startsWith(BANNER), 500);
			if (r) return text.decode(r.data);
		}
		return null;
	}

	private async wifi(payload: Uint8Array) {
		const r = await this.request(WIFI, payload, (d) => d.length === 17, 3000);
		if (!r) return null;
		if (r.status !== 0) throw new Esp32Error('refused', `the bridge refused the network: status ${r.status}`);
		return { connected: r.data[1] !== 0, address: Array.from(r.data.slice(2, 6)).join('.') };
	}

	/** Stores the network and waits for the address of the bridge. A bridge that does not join forgets it. */
	async join(network: Network, key: Uint8Array, ms: number): Promise<string> {
		const text = new TextEncoder();
		const [ssid, pass] = [text.encode(network.ssid), text.encode(network.password)];
		await this.wifi(concat([1, ssid.length], ssid, [pass.length], pass, key));
		for (const end = Date.now() + ms; Date.now() < end; ) {
			await pause(1000);
			const state = await this.wifi(new Uint8Array(0));
			if (state?.connected && state.address !== '0.0.0.0') return state.address;
		}
		await this.wifi(Uint8Array.of(1));
		throw new Esp32Error('noJoin');
	}
}

export interface Network {
	ssid: string;
	password: string;
}

/** Whether the bridge takes the network: the lengths count bytes. */
export function validNetwork({ ssid, password }: Network): boolean {
	const text = new TextEncoder();
	const [s, p] = [text.encode(ssid).length, text.encode(password).length];
	return s > 0 && s <= 32 && (p === 0 || (p >= 8 && p <= 64));
}

/** The address of the bridge on the network and the key of its link. */
export interface BridgeLink {
	address: string;
	key: string;
}

export type SetupStep = { step: 'connect' } | { step: 'flash'; percent: number } | { step: 'start' } | { step: 'join' };

export interface BoardSetup {
	port: SerialPortLike;
	/** Reads the merged image for a chip. A board that runs the wanted build already does not need it. */
	image: (chip: Esp32Chip) => Promise<Uint8Array>;
	/** The build in the brackets of the banner. */
	build: string | null;
	/** Without a network the bridge works on USB. */
	network: Network | null;
	onstep: (step: SetupStep) => void;
	/** How long the bridge may take to start, and to join the network. */
	startMs?: number;
	joinMs?: number;
}

async function withBridge<T>(port: SerialPortLike, use: (bridge: Bridge) => Promise<T>): Promise<T> {
	const line = await Line.open(port, BRIDGE_BAUD);
	try {
		await line.signals(false, false);
		return await use(new Bridge(line));
	} finally {
		await line.close().catch(() => {});
	}
}

/** Brings the board to the wanted firmware and mode. The port is closed after it. */
export async function setupBoard(setup: BoardSetup): Promise<BridgeLink | null> {
	const { port, network, onstep } = setup;
	onstep({ step: 'connect' });
	const running = await withBridge(port, (b) => b.banner(3000));
	// A build for another chip than the ESP32 names it after the parenthesis.
	if (setup.build === null || !running?.includes(`(${setup.build})`)) {
		onstep({ step: 'flash', percent: 0 });
		await flashBoard(port, setup.image, (percent) => onstep({ step: 'flash', percent }));
	}
	onstep({ step: 'start' });
	return withBridge(port, async (bridge) => {
		if ((await bridge.banner(setup.startMs ?? 15_000)) === null) throw new Esp32Error('noStart');
		if (!network) return null;
		onstep({ step: 'join' });
		const key = crypto.getRandomValues(new Uint8Array(32));
		const address = await bridge.join(network, key, setup.joinMs ?? 40_000);
		return { address, key: hex(key) };
	});
}

interface SerialLike {
	requestPort(): Promise<SerialPortLike>;
}

/** Web Serial, or why this page has none: it needs HTTPS and a browser that has it. */
export function webSerial(): SerialLike | 'insecure' | 'unsupported' {
	if ('serial' in navigator) return navigator.serial as SerialLike;
	return window.isSecureContext ? 'unsupported' : 'insecure';
}
