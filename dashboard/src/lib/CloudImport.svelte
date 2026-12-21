<script lang="ts">
	import { errorText } from './actions.ts';
	import { auth } from './auth.svelte.ts';
	import { refusal } from './backup.ts';
	import {
		clash,
		cloudLogin,
		cloudTargets,
		defaultTarget,
		endCloudLogin,
		importCloudRooms,
		readCloudHome,
		selection,
		startCloudLogin,
		type CloudLogin,
		type CloudRoom,
		type CloudSnapshot,
		type CloudTarget
	} from './cloudimport.ts';
	import { data } from './data.svelte.ts';
	import { t } from './i18n.svelte.ts';
	import Icon from './Icon.svelte';
	import { install } from './install.svelte.ts';
	import { zoneName } from './zones.ts';

	const options = { token: () => auth.token };
	const uid = $props.id();
	let dialog: HTMLDialogElement | undefined = $state();
	let login = $state<CloudLogin | null>(null);
	let homes = $state<{ id: number; name: string }[]>([]);
	let home = $state<number | null>(null);
	let snapshot = $state.raw<CloudSnapshot | null>(null);
	let targets = $state<CloudTarget[]>([]);
	let busy = $state<'login' | 'read' | 'write' | null>(null);
	let error = $state<string | null>(null);
	let done = $state<number | null>(null);

	const zones = $derived(data.zones?.declared ?? []);
	const picked = $derived(targets.filter((x) => x !== 'skip').length);
	const twice = $derived(clash(targets));

	export function show() {
		login = snapshot = null;
		error = done = home = null;
		homes = [];
		dialog?.showModal();
	}

	/** The token of the cloud does not outlive the dialog. */
	function closed() {
		if (login) void endCloudLogin(options).catch(() => {});
		login = null;
	}

	function explain(e: unknown) {
		const why = refusal(e);
		error = why === 'admin' ? t('cloud.adminOnly') : why === 'token' ? t('cloud.needsToken') : errorText(e);
	}

	async function run<T>(step: 'login' | 'read' | 'write', call: () => Promise<T>): Promise<T | undefined> {
		busy = step;
		error = null;
		try {
			return await call();
		} catch (e) {
			explain(e);
			return undefined;
		} finally {
			busy = null;
		}
	}

	async function start() {
		login = (await run('login', () => startCloudLogin(options))) ?? null;
	}

	// The page asks while the login is open, at the pace that tado wants.
	$effect(() => {
		if (login?.state !== 'pending') return;
		let stop = false;
		const every = (login.interval_sec ?? 5) * 1000 + 250;
		let timer = setTimeout(ask, every);
		async function ask() {
			try {
				const now = await cloudLogin(options);
				if (stop) return;
				if (now.state !== 'pending') {
					homes = now.homes ?? [];
					login = now;
					if (homes.length === 1) void read(homes[0]!.id);
					return;
				}
			} catch (e) {
				// One question without an answer is no end: the next one can work.
				if (stop) return;
				if (refusal(e)) return explain(e);
			}
			timer = setTimeout(ask, every);
		}
		return () => {
			stop = true;
			clearTimeout(timer);
		};
	});

	async function read(id: number) {
		home = id;
		const got = await run('read', () => readCloudHome(id, options));
		login = null; // The daemon dropped it with the read, also with one that failed.
		if (!got) return;
		targets = got.zones.map((room) => defaultTarget(room, zones));
		snapshot = got;
	}

	async function write(event: SubmitEvent) {
		event.preventDefault();
		if (!snapshot || picked === 0 || twice) return;
		const chosen = selection(snapshot, targets);
		const ok = await run('write', () => importCloudRooms(chosen, options));
		if (ok) done = ok.zones.length;
		await Promise.all([data.refresh(), install.load()]);
	}

	function choose(i: number, value: string) {
		targets[i] = value === 'skip' || value === 'new' ? value : Number(value);
	}

	/** What the cloud gives for a room. */
	function contents(room: CloudRoom): string {
		const parts = [];
		if (room.blocks.length > 0) parts.push(t('cloud.has.schedule'));
		if (room.open_window !== undefined) parts.push(t('cloud.has.window'));
		if (room.early_start !== undefined) parts.push(t('cloud.has.earlyStart'));
		if (room.device_overlay_end !== undefined) parts.push(t('cloud.has.overlay'));
		if (room.away_temperature_c !== undefined) parts.push(t('cloud.has.away'));
		return parts.length > 0 ? parts.join(', ') : t('cloud.has.name');
	}
</script>

<dialog bind:this={dialog} aria-labelledby="{uid}-title" onclose={closed} data-testid="cloud-import">
	<form onsubmit={write}>
		<h2 id="{uid}-title">{t('cloud.title')}</h2>
		{#if error}
			<p class="notice tone-fault" role="alert"><Icon name="fault" /><span>{error}</span></p>
		{/if}

		{#if done !== null}
			<p class="notice tone-idle" role="status"><Icon name="check" /><span>{t('cloud.done', { n: done })}</span></p>
		{:else if snapshot}
			<p>{t('cloud.rooms')}</p>
			{#if snapshot.zones.length === 0}<p class="muted">{t('cloud.none')}</p>{/if}
			<ul class="rooms">
				{#each snapshot.zones as room, i (room.id)}
					{@const into = cloudTargets(room, zones)}
					<li>
						<label class="field">
							<span class="name">{room.name} <span class="small muted">{contents(room)}</span></span>
							<select class="input" value={String(targets[i])} onchange={(e) => choose(i, e.currentTarget.value)}>
								<option value="skip">{t('cloud.to.skip')}</option>
								{#if into.canCreate}<option value="new">{t('cloud.to.new')}</option>{/if}
								{#each into.rooms as zone (zone.number)}
									<option value={String(zone.number)}>{t('cloud.to.room', { name: zoneName(zone, t('zone.hotWaterName')) })}</option>
								{/each}
							</select>
						</label>
					</li>
				{/each}
			</ul>
			{#if twice}
				<p class="notice tone-warning" role="alert"><Icon name="warning" /><span>{t('cloud.twice')}</span></p>
			{:else if targets.some((x) => typeof x === 'number')}
				<p class="notice tone-warning"><Icon name="warning" /><span>{t('cloud.replaces')}</span></p>
			{/if}
		{:else if busy === 'read'}
			<p class="notice tone-warning" role="status"><Icon name="refresh" /><span>{t('cloud.reading')}</span></p>
		{:else if login?.state === 'pending'}
			<p>{t('cloud.login')}</p>
			<p>
				<a class="btn primary" href={login.url} target="_blank" rel="noopener noreferrer" data-testid="cloud-link">
					<Icon name="globe" size={18} />{t('cloud.login.open')}
				</a>
			</p>
			<p>{t('cloud.login.code')} <strong class="num">{login.code}</strong></p>
			<p class="small muted" role="status">{t('cloud.login.waiting')}</p>
		{:else if login?.state === 'ready'}
			{#if homes.length === 0}
				<p class="muted">{t('cloud.noHome')}</p>
			{:else}
				<p>{t('cloud.home')}</p>
				<div class="row">
					{#each homes as h (h.id)}
						<button class="btn" type="button" aria-pressed={home === h.id} onclick={() => void read(h.id)}>{h.name}</button>
					{/each}
				</div>
			{/if}
		{:else}
			<p>{t('cloud.body')}</p>
			<p class="small muted">{t('cloud.privacy')}</p>
			{#if login?.state === 'expired' || login?.state === 'none'}
				<p class="notice tone-warning" role="alert"><Icon name="warning" /><span>{t('cloud.login.expired')}</span></p>
			{/if}
		{/if}

		<div class="row actions">
			<button class="btn" type="button" disabled={busy === 'write'} onclick={() => dialog?.close()}>
				{t(done === null ? 'action.cancel' : 'cloud.close')}
			</button>
			{#if done === null && snapshot}
				<button class="btn primary" type="submit" disabled={busy !== null || picked === 0 || twice} data-testid="cloud-write">
					{t('cloud.write', { n: picked })}
				</button>
			{:else if done === null && busy !== 'read' && login?.state !== 'pending' && login?.state !== 'ready'}
				<button class="btn primary" type="button" disabled={busy !== null} onclick={() => void start()} data-testid="cloud-start">
					{t('cloud.start')}
				</button>
			{/if}
		</div>
	</form>
</dialog>

<style>
	dialog {
		width: min(34rem, calc(100vw - 2rem));
		padding: 1.5rem;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius-lg);
		background: var(--surface);
		color: var(--text);
	}

	dialog::backdrop {
		background: color-mix(in srgb, var(--navy) 55%, transparent);
	}

	form {
		display: grid;
		gap: 1rem;
	}

	.rooms {
		display: grid;
		gap: 1rem;
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.name .small {
		display: block;
		font-weight: 400;
	}

	.actions {
		justify-content: flex-end;
	}
</style>
