<script lang="ts">
	import { errorText } from './actions.ts';
	import { auth } from './auth.svelte.ts';
	import { refusal } from './backup.ts';
	import {
		AWAY_OFF_C,
		clash,
		cloudLogin,
		cloudTargets,
		defaultTarget,
		endCloudLogin,
		importCloudRooms,
		readCloudHome,
		roomChange,
		selection,
		startCloudLogin,
		type CloudLogin,
		type CloudSnapshot,
		type RoomSetting
	} from './cloudimport.ts';
	import { data } from './data.svelte.ts';
	import { fmt, t } from './i18n.svelte.ts';
	import Icon from './Icon.svelte';
	import { install } from './install.svelte.ts';
	import { fromView, HEATING_RANGE, HOT_WATER_RANGE, type Group } from './schedule.ts';
	import ScheduleWeek from './ScheduleWeek.svelte';
	import { api } from './session.ts';
	import type { InstallZone } from './types.ts';
	import { zoneName } from './zones.ts';

	const options = { token: () => auth.token };
	const uid = $props.id();
	let dialog: HTMLDialogElement | undefined = $state();
	let login = $state<CloudLogin | null>(null);
	let homes = $state<{ id: number; name: string }[]>([]);
	let home = $state<number | null>(null);
	let snapshot = $state.raw<CloudSnapshot | null>(null);
	/** The rooms of freedo. */
	let zones = $state.raw<InstallZone[]>([]);
	let targets = $state<('new' | number)[]>([]);
	let marked = $state<boolean[]>([]);
	/** The home program of each room of freedo, null without one. */
	let weeks = $state.raw(new Map<number, Group[] | null>());
	let busy = $state<'login' | 'read' | 'write' | null>(null);
	let error = $state<string | null>(null);
	let done = $state<number | null>(null);
	/** Counts the closings: an answer that comes after one is dropped. */
	let session = 0;

	const rooms = $derived(
		(snapshot?.zones ?? []).map((room, i) => {
			const target = targets[i]!;
			const zone = zones.find((z) => z.number === target);
			const change = roomChange(room, zone, zone && weeks.get(zone.number));
			return { room, target, zone, change, into: cloudTargets(room, zones), picked: marked[i]! && !change.same };
		})
	);
	const open = $derived(rooms.filter((r) => !r.change.same).length);
	const picked = $derived(rooms.filter((r) => r.picked).length);
	const replaced = $derived(rooms.filter((r) => r.picked && r.zone).length);
	const chosen = $derived(rooms.map((r) => (r.picked ? r.target : 'skip')));
	const twice = $derived(clash(chosen));
	/** The time zone that the import changes. A fixed offset of the daemon wins over it, so nothing moves then. */
	const newTimezone = $derived.by(() => {
		const now = data.health?.timezone?.name;
		const next = snapshot?.timezone;
		return picked > 0 && next && now && now !== 'fixed offset' && now !== next ? next : null;
	});

	export function show() {
		login = snapshot = null;
		error = done = home = null;
		homes = [];
		dialog?.showModal();
	}

	/** The token of the cloud does not outlive the dialog. */
	function closed() {
		session++;
		busy = null;
		if (login) void endCloudLogin(options).catch(() => {});
		login = null;
	}

	function explain(e: unknown) {
		const why = refusal(e);
		error = why === 'admin' ? t('cloud.adminOnly') : why === 'token' ? t('cloud.needsToken') : errorText(e);
	}

	async function run<T>(step: 'login' | 'read' | 'write', call: () => Promise<T>): Promise<T | undefined> {
		const mine = session;
		busy = step;
		error = null;
		try {
			return await call();
		} catch (e) {
			if (mine === session) explain(e);
			return undefined;
		} finally {
			if (mine === session) busy = null;
		}
	}

	async function start() {
		const mine = session;
		const started = await run('login', () => startCloudLogin(options));
		if (mine === session) login = started ?? null;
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
		const mine = session;
		home = id;
		// The rooms of freedo come first: the read of the cloud ends the login, and a failure here must keep it.
		if (!(await run('read', compare)) || mine !== session) return;
		const got = await run('read', () => readCloudHome(id, options));
		if (mine !== session) return;
		login = null; // The daemon dropped it with the read, also with one that failed.
		if (!got) return;
		targets = got.zones.map((room) => defaultTarget(room, zones));
		// A new room is taken over. One that exists stays as it is until the user selects it.
		marked = targets.map((target) => target === 'new');
		snapshot = got;
	}

	/** Reads what the rooms of freedo hold now, to show what the import changes. */
	async function compare(): Promise<true> {
		const now = await api.installZones();
		weeks = new Map(
			await Promise.all(
				now.map(async (z) => {
					const view = await api.schedule(z.number);
					return [z.number, view && fromView(view)] as const;
				})
			)
		);
		zones = now;
		return true;
	}

	const shown = () => JSON.stringify(rooms.map((x) => [x.target, x.change]));

	/** Whether the cards still show what the import does. A room can change while the dialog is open. */
	function stillTrue(before: string): boolean {
		rooms.forEach(({ room, target, into }, i) => {
			if (target === 'new' ? into.canCreate : into.rooms.some((z) => z.number === target)) return;
			targets[i] = defaultTarget(room, zones);
			marked[i] = false;
		});
		return shown() === before;
	}

	async function write(event: SubmitEvent) {
		event.preventDefault();
		if (!snapshot || picked === 0 || twice) return;
		const mine = session;
		const before = shown();
		if (!(await run('write', compare)) || mine !== session) return;
		if (!stillTrue(before)) {
			error = t('cloud.changed');
			return;
		}
		const body = selection(snapshot, chosen);
		const ok = await run('write', () => importCloudRooms(body, options));
		if (ok && mine === session) done = ok.zones.length;
		await Promise.all([data.refresh(), install.load()]);
	}

	/** A room that the user sends to another one is a room to import. */
	function choose(i: number, value: string) {
		targets[i] = value === 'new' ? value : Number(value);
		marked[i] = true;
	}

	function markAll() {
		const all = picked < open;
		marked = marked.map(() => all);
	}

	const labels = {
		window: 'opt.windowDetection',
		earlyStart: 'opt.earlyStart',
		endRule: 'cloud.set.endRule',
		away: 'opt.away'
	} as const;

	function text(s: RoomSetting): string {
		switch (s.key) {
			case 'window':
				return s.sec > 0 ? fmt.duration(s.sec) : t('schedule.off');
			case 'earlyStart':
				return t(s.on ? 'cloud.set.on' : 'cloud.set.off');
			case 'endRule':
				if (s.rule === 'timer') return fmt.duration(s.sec);
				return t(s.rule === 'manual' ? 'ends.manual' : 'ends.until_next');
			case 'away':
				return s.c > AWAY_OFF_C ? fmt.degrees(s.c) : t('schedule.off');
		}
	}
</script>

<dialog bind:this={dialog} class:wide={snapshot !== null && done === null} aria-labelledby="{uid}-title" onclose={closed} data-testid="cloud-import">
	<form onsubmit={write}>
		<h2 id="{uid}-title">{t('cloud.title')}</h2>
		{#if error && !(snapshot && done === null)}
			<p class="notice tone-fault" role="alert"><Icon name="fault" /><span>{error}</span></p>
		{/if}

		{#if done !== null}
			<p class="notice tone-idle" role="status"><Icon name="check" /><span>{t('cloud.done', { n: done })}</span></p>
		{:else if snapshot}
			{#if rooms.length === 0}
				<p class="muted">{t('cloud.none')}</p>
			{:else}
				<div class="intro">
					<p class="muted">{t('cloud.rooms')}</p>
					{#if open > 1}
						<button class="link" type="button" onclick={markAll} data-testid="cloud-all">
							{t(picked < open ? 'cloud.selectAll' : 'cloud.selectNone')}
						</button>
					{/if}
				</div>
			{/if}
			<ul class="rooms">
				{#each rooms as { room, target, zone, change, into, picked: on }, i (room.id)}
					<li class="card" class:same={change.same} class:on data-testid="cloud-room">
						<div class="top">
							<div>
								{#if change.same}
									<span class="name">{room.name}</span>
								{:else}
									<label class="name" for="{uid}-{i}">{room.name}</label>
								{/if}
								<p class="small muted">
									<span id="{uid}-{i}-to">
										{#if change.same}{t(room.blocks.length > 0 ? 'cloud.to.same' : 'cloud.week.none')}
										{:else if zone}{t('cloud.to.replaces', { name: zoneName(zone, t('zone.hotWaterName')) })}
										{:else}{t('cloud.to.isNew')}{/if}
									</span>
									{#if into.rooms.length + Number(into.canCreate) > 1}
										<span class="change">
											<select
												value={String(target)}
												aria-label={t('cloud.to.changeLabel', { name: room.name })}
												onchange={(e) => choose(i, e.currentTarget.value)}
											>
												{#if into.canCreate}<option value="new">{t('cloud.to.new')}</option>{/if}
												{#each into.rooms as z (z.number)}
													<option value={String(z.number)}>{t('cloud.to.room', { name: zoneName(z, t('zone.hotWaterName')) })}</option>
												{/each}
											</select>
											<span aria-hidden="true">{t('cloud.to.change')}</span>
										</span>
									{/if}
								</p>
							</div>
							{#if !change.same}
								<input
									id="{uid}-{i}"
									type="checkbox"
									aria-describedby="{uid}-{i}-to"
									checked={on}
									onchange={(e) => (marked[i] = e.currentTarget.checked)}
								/>
								<span class="tick" aria-hidden="true"><Icon name="check" size={16} /></span>
							{/if}
						</div>
						{#if !change.same}
							{#if change.week}
								<ScheduleWeek compact groups={change.week} range={room.type === 'HOT_WATER' ? HOT_WATER_RANGE : HEATING_RANGE} />
							{:else}
								<p class="small muted">{t(room.blocks.length > 0 ? 'cloud.week.same' : 'cloud.week.none')}</p>
							{/if}
							{#if change.settings.length > 0}
								<dl>
									{#each change.settings as { before, after } (after.key)}
										<div>
											<dt>{t(labels[after.key])}</dt>
											<dd>
												{#if before}
													<span class="sr-only">{t('cloud.set.before')}</span>
													<s>{text(before)}</s>
													<span class="sr-only">{t('cloud.set.after')}</span>
												{/if}
												{text(after)}
											</dd>
										</div>
									{/each}
								</dl>
							{:else if zone}
								<p class="small muted">{t('cloud.week.only')}</p>
							{/if}
						{/if}
					</li>
				{/each}
			</ul>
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
			{#if done === null && snapshot}
				{#if error}
					<p class="notice tone-fault" role="alert"><Icon name="fault" /><span>{error}</span></p>
				{/if}
				{#if twice}
					<p class="notice tone-warning" role="alert"><Icon name="warning" /><span>{t('cloud.twice')}</span></p>
				{/if}
			{/if}
			{#if done === null && rooms.length > 0}
				<p class="small muted" role="status">
					{#if open === 0}{t('cloud.note.same')}
					{:else if picked === 0}{t('cloud.note.none')}
					{:else if replaced > 0}{t('cloud.note.replaces', { n: replaced })}
					{:else}{t('cloud.note.new')}{/if}
					{#if newTimezone}{t('cloud.note.timezone', { zone: newTimezone })}{/if}
				</p>
			{/if}
			<button class="btn" type="button" disabled={busy === 'write'} onclick={() => dialog?.close()}>
				{t(done === null ? 'action.cancel' : 'cloud.close')}
			</button>
			{#if done === null && snapshot}
				<button class="btn primary" type="submit" disabled={busy !== null || picked === 0 || twice} data-testid="cloud-write">
					{t('cloud.write')}{picked > 0 ? ` (${picked})` : ''}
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

	/* The actions stay in view while the rooms scroll under them. */
	.wide {
		width: min(42.5rem, calc(100vw - 2rem));
		padding-bottom: 0;
		scroll-padding-bottom: 8rem;
	}

	.wide .actions {
		position: sticky;
		bottom: 0;
		z-index: 2;
		margin: 0 -1.5rem;
		padding: 0.9rem 1.5rem;
		border-top: 1px solid var(--border);
		background: var(--surface);
	}

	dialog::backdrop {
		background: color-mix(in srgb, var(--navy) 55%, transparent);
	}

	form {
		display: grid;
		gap: 1rem;
	}

	.intro {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 0 1rem;
	}

	.wide p {
		margin: 0;
	}

	.link {
		min-height: 2.75rem;
		padding: 0;
		border: 0;
		background: none;
		color: var(--link);
		font: inherit;
		font-size: var(--text-small-size);
		font-weight: var(--weight-semibold);
		cursor: pointer;
	}

	.rooms {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(17rem, 100%), 1fr));
		gap: 0.75rem;
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.card {
		position: relative;
		isolation: isolate;
		display: flex;
		flex-direction: column;
		gap: 0.65rem;
		min-width: 0;
		padding: 0.9rem;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius-lg);
		background: var(--ground);
	}

	.card:not(.same):hover {
		border-color: var(--accent);
	}

	.card.on {
		border-color: var(--link);
		background: light-dark(var(--ice), color-mix(in srgb, var(--action) 45%, var(--surface)));
		box-shadow: inset 0 0 0 1px var(--link);
	}

	.card.same {
		border-style: dashed;
		background: none;
	}

	.card:has(input:focus-visible) {
		outline: 3px solid var(--accent);
		outline-offset: 2px;
	}

	.top {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 0.6rem;
	}

	.name {
		font-family: var(--font-display);
		font-weight: var(--weight-semibold);
		overflow-wrap: anywhere;
	}

	/* The whole card is the label of its checkbox. It lies over the bars of the week, which are positioned too. */
	label.name::after {
		content: '';
		position: absolute;
		z-index: 1;
		inset: 0;
		border-radius: inherit;
		cursor: pointer;
	}

	.top input {
		position: absolute;
		opacity: 0;
		pointer-events: none;
	}

	.tick {
		flex: none;
		display: grid;
		place-items: center;
		width: 1.65rem;
		height: 1.65rem;
		border: 2px solid var(--border-strong);
		border-radius: 50%;
		color: transparent;
	}

	.on .tick {
		border-color: var(--link);
		background: var(--action);
		color: var(--action-text);
	}

	/* The native select lies unseen over the word, above the label of the card. */
	.change {
		position: relative;
		z-index: 2;
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.change select {
		position: absolute;
		inset: -0.75rem -0.5rem;
		width: calc(100% + 1rem);
		opacity: 0;
		font-size: 1rem;
		cursor: pointer;
	}

	.change:has(select:focus-visible) {
		outline: 3px solid var(--accent);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	dl {
		display: grid;
		gap: 0.2rem;
		margin: 0;
		font-size: var(--text-small-size);
	}

	dl div {
		display: flex;
		justify-content: space-between;
		gap: 0.75rem;
	}

	dt,
	s {
		color: var(--text-muted);
	}

	dd {
		margin: 0;
		font-weight: var(--weight-semibold);
		text-align: right;
	}

	s {
		font-weight: var(--weight-regular);
	}

	.actions p {
		flex: 1 1 12rem;
	}

	.actions .notice {
		flex-basis: 100%;
	}

	.actions {
		justify-content: flex-end;
	}
</style>
