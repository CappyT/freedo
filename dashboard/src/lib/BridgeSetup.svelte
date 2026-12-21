<script lang="ts">
	import { refusal } from './backup.ts';
	import { Esp32Error, setupBoard, validNetwork, webSerial, type BridgeLink, type Network, type SetupStep } from './esp32.ts';
	import { t } from './i18n.svelte.ts';
	import Icon from './Icon.svelte';
	import { moveToBridge, readBridgeImage } from './session.ts';
	import type { BridgeFirmware } from './types.ts';

	/**
	 * install: the daemon writes the first firmware to the board at the server. move: it moves a bridge on
	 * USB to Wi-Fi. browser: this page writes the firmware to a board at this computer.
	 */
	type Task = 'install' | 'move' | 'browser';

	interface Props {
		bridge: BridgeFirmware;
		/** Starts the work of the daemon, with the network for the Wi-Fi mode. */
		onhost: (wifi?: Network) => void;
		/** The dialog closed, and a move can have changed the state of the bridge. */
		onclosed: () => void;
	}

	let { bridge, onhost, onclosed }: Props = $props();
	const uid = $props.id();
	let dialog: HTMLDialogElement | undefined = $state();
	let task = $state<Task>('browser');
	let mode = $state<'usb' | 'wifi'>('usb');
	let ssid = $state('');
	let password = $state('');
	let step = $state<SetupStep | { step: 'link' } | null>(null);
	let error = $state<string | null>(null);
	let result = $state<{ link: BridgeLink | null; moved: boolean } | null>(null);

	const serial = $derived(task === 'browser' ? webSerial() : null);
	const blocked = $derived(typeof serial === 'string' ? serial : null);
	// Without the add-on the daemon cannot change its own link, so only the browser shows the key.
	const choice = $derived(task === 'browser' || (task === 'install' && bridge.link));
	const network = $derived(mode === 'wifi' ? { ssid, password } : null);
	const ready = $derived(network === null || validNetwork(network));
	const title = $derived(
		t(
			task === 'install'
				? 'settings.bridgeFw.install.title'
				: task === 'move'
					? 'settings.bridgeFw.toWifi'
					: 'settings.bridgeFw.board'
		)
	);

	export function show(next: Task) {
		task = next;
		mode = next === 'move' ? 'wifi' : 'usb';
		error = result = step = null;
		dialog?.showModal();
	}

	function reason(e: unknown): string {
		if (e instanceof Esp32Error) {
			if (e.reason === 'silent' || e.reason === 'chip' || e.reason === 'noStart' || e.reason === 'noJoin') {
				return t(`settings.bridgeFw.err.${e.reason}`);
			}
		}
		const why = refusal(e);
		if (why === 'admin') return t('settings.bridgeFw.adminOnly');
		if (why === 'token') return t('settings.bridgeFw.needsToken');
		return t('settings.bridgeFw.err.other', { error: e instanceof Error ? e.message : String(e) });
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready || step) return;
		const wanted = network && { ...network };
		if (task !== 'browser') {
			password = '';
			dialog?.close();
			onhost(wanted ?? undefined);
			return;
		}
		if (serial === null || typeof serial === 'string') return;
		error = null;
		let port;
		try {
			port = await serial.requestPort();
		} catch {
			return; // The person closed the list of ports.
		}
		step = { step: 'connect' };
		try {
			const link = await setupBoard({
				port,
				image: readBridgeImage,
				build: bridge.available,
				network: wanted,
				onstep: (s) => (step = s)
			});
			password = '';
			if (link && bridge.link) {
				step = { step: 'link' };
				try {
					await moveToBridge(link);
					result = { link, moved: true };
				} catch (e) {
					error = t('settings.bridgeFw.linkFailed', { error: e instanceof Error ? e.message : String(e) });
					result = { link, moved: false };
				}
			} else {
				result = { link, moved: false };
			}
		} catch (e) {
			error = reason(e);
		}
		step = null;
	}
</script>

<!-- A started installation holds the dialog open: closing it would leave half a firmware on the board unseen. -->
<dialog bind:this={dialog} aria-labelledby="{uid}-title" onclose={onclosed} oncancel={(e) => step && e.preventDefault()} data-testid="bridge-setup">
	<form onsubmit={submit}>
		<h2 id="{uid}-title">{title}</h2>

		{#if blocked}
			<p class="notice tone-warning"><Icon name="warning" /><span>{t(`settings.bridgeFw.${blocked}`)}</span></p>
		{:else if step}
			<p class="notice tone-warning" role="status" data-testid="bridge-step">
				<Icon name="refresh" />
				<span>{t(`settings.bridgeFw.step.${step.step}`, { percent: step.step === 'flash' ? step.percent : 0 })}</span>
			</p>
			<progress max="100" value={step.step === 'flash' ? step.percent : undefined} aria-label={title}></progress>
		{:else}
			{#if error}
				<p class="notice tone-fault" role="alert"><Icon name="fault" /><span>{error}</span></p>
			{/if}
			{#if result}
				{#if !result.link}
					<p class="notice tone-idle" role="status"><Icon name="check" /><span>{t('settings.bridgeFw.done.usb')}</span></p>
				{:else if result.moved}
					<p class="notice tone-idle" role="status">
						<Icon name="check" /><span>{t('settings.bridgeFw.done.wifi', { address: result.link.address })}</span>
					</p>
				{:else}
					<p>{t('settings.bridgeFw.done.manual')}</p>
					<dl>
						<dt>{t('settings.bridgeFw.address')}</dt>
						<dd class="num">{result.link.address}</dd>
						<dt>{t('settings.bridgeFw.key')}</dt>
						<dd><code>{result.link.key}</code></dd>
					</dl>
				{/if}
			{:else}
				<p>
					{#if task === 'install'}
						{t('settings.bridgeFw.install.body', { version: bridge.available ?? '', port: bridge.port ?? '' })}
					{:else if task === 'move'}
						{t('settings.bridgeFw.mode.wifi.sub')}
					{:else}
						{t('settings.bridgeFw.board.hint')}
					{/if}
				</p>
				{#if choice}
					<fieldset>
						<legend>{t('settings.bridgeFw.mode')}</legend>
						<label class="mode">
							<input type="radio" name="{uid}-mode" value="usb" bind:group={mode} />
							<span>
								{t('settings.bridgeFw.mode.usb')}
								<span class="small muted">
									{t(task === 'browser' ? 'settings.bridgeFw.mode.usb.browser' : 'settings.bridgeFw.mode.usb.host')}
								</span>
							</span>
						</label>
						<label class="mode">
							<input type="radio" name="{uid}-mode" value="wifi" bind:group={mode} />
							<span>
								{t('settings.bridgeFw.mode.wifi')}
								<span class="small muted">{t('settings.bridgeFw.mode.wifi.sub')}</span>
							</span>
						</label>
					</fieldset>
				{/if}
				{#if mode === 'wifi'}
					<label class="field">
						<span>{t('settings.bridgeFw.ssid')}</span>
						<input class="input" bind:value={ssid} autocomplete="off" autocapitalize="none" spellcheck="false" />
					</label>
					<label class="field">
						<span>{t('settings.bridgeFw.password')}</span>
						<input class="input" type="password" bind:value={password} autocomplete="off" />
					</label>
				{/if}
			{/if}
		{/if}

		{#if !step}
			<div class="row actions">
				<button class="btn" type="button" onclick={() => dialog?.close()}>
					{t(result || blocked ? 'settings.bridgeFw.close' : 'action.cancel')}
				</button>
				{#if !result && !blocked}
					<button class="btn primary" type="submit" disabled={!ready} data-testid="bridge-start">
						{t(task === 'install' ? 'settings.bridgeFw.install' : 'settings.bridgeFw.start')}
					</button>
				{/if}
			</div>
		{/if}
	</form>
</dialog>

<style>
	dialog {
		width: min(30rem, calc(100vw - 2rem));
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

	fieldset {
		display: grid;
		gap: 0.75rem;
		margin: 0;
		padding: 0;
		border: 0;
	}

	legend {
		margin-bottom: 0.5rem;
		font-weight: 600;
	}

	.mode {
		display: flex;
		gap: 0.75rem;
		align-items: flex-start;
	}

	.mode .small {
		display: block;
	}

	progress {
		width: 100%;
		accent-color: var(--action);
	}

	dl {
		margin: 0;
	}

	dd {
		margin: 0 0 0.5rem;
		overflow-wrap: anywhere;
		user-select: all;
	}

	.actions {
		justify-content: flex-end;
	}
</style>
