<script lang="ts">
	import { onMount } from 'svelte';
	import { errorText } from './actions.ts';
	import { refusal } from './backup.ts';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import { data } from './data.svelte.ts';
	import { t } from './i18n.svelte.ts';
	import { install } from './install.svelte.ts';
	import { groupByFamily, setAndRead } from './interfacemodule.ts';
	import { api, setModule } from './session.ts';
	import { toasts } from './toast.svelte.ts';
	import type { InterfaceModule } from './types.ts';

	interface Props {
		/** The wall thermostat. */
		short: string;
	}

	let { short }: Props = $props();

	let view = $state<InterfaceModule | null>(null);
	let problem = $state<string | null>(null);
	let choice = $state('');
	let busy = $state(false);
	let confirmSet: ConfirmDialog | undefined = $state();
	let confirmClear: ConfirmDialog | undefined = $state();

	// A thermostat that drives no boiler needs no id. Until the page has read the installation, it
	// does not know which case applies, so it offers no id.
	const offerIds = $derived(install.info !== null && !install.info.no_boiler);
	// Without a boiler connection a held id only drives a boiler output, a relay for example.
	const offerClear = $derived(install.info !== null && install.info.no_boiler && view !== null && view.module !== null);
	const groups = $derived(groupByFamily(view?.known ?? []));
	const chosen = $derived(view?.known.find((k) => String(k.module) === choice));

	async function load() {
		try {
			view = await api.interfaceModule(short);
			problem = null;
		} catch (error) {
			problem = errorText(error);
		}
	}

	/** Writes the id, or clears it with null, and reads the view again. */
	async function write(module: number | null, saved: string) {
		busy = true;
		try {
			const done = await setAndRead(short, module, view?.module ?? undefined, {
				put: setModule,
				get: api.interfaceModule
			});
			choice = '';
			toasts.push('ok', saved);
			if (done.view) {
				view = done.view;
				problem = null;
			} else if (view) {
				// The id is stored. Only the list of known ids is old.
				view = { ...view, ...done.written };
				problem = t('devices.module.reloadFailed');
			}
			await data.refresh();
		} catch (error) {
			// A 403 is a Home Assistant user who is not an administrator.
			toasts.push('error', refusal(error) === 'admin' ? t('devices.module.adminOnly') : errorText(error));
			// A report may have set the id since the page read it.
			await load();
		}
		busy = false;
	}

	function set() {
		if (chosen) void write(chosen.module, t('devices.module.saved'));
	}

	function clear() {
		void write(null, t('devices.module.cleared'));
	}

	onMount(load);
</script>

<div class="module">
	{#if problem}<p class="note tone-fault">{problem}</p>{/if}
	{#if view}
		<dl class="data">
			<div>
				<dt>{t('devices.module.title')}</dt>
				<dd class="num">
					{view.module !== null ? `${view.module} · ${view.family}` : view.cleared ? t('devices.module.none') : '-'}
				</dd>
			</div>
		</dl>
		{#if view.module === null && offerIds}
			<form
				class="set"
				onsubmit={(e) => {
					e.preventDefault();
					confirmSet?.show();
				}}
			>
				<p class="note">{t('devices.module.unknown')}</p>
				<label class="field">
					<span>{t('devices.module.choose')}</span>
					<select class="input" bind:value={choice} data-testid="module-select">
						<option value="">{t('devices.module.pick')}</option>
						{#each groups as group (group.family)}
							<optgroup label={group.family}>
								{#each group.ids as id (id)}<option value={String(id)}>{id}</option>{/each}
							</optgroup>
						{/each}
					</select>
				</label>
				<div>
					<button class="btn primary" type="submit" disabled={busy || !chosen}>{t('devices.module.set')}</button>
				</div>
			</form>
		{/if}
		{#if offerClear}
			<div class="set">
				<p class="note">{t('devices.module.noBoiler')}</p>
				<div>
					<button class="btn" type="button" disabled={busy} data-testid="module-clear" onclick={() => confirmClear?.show()}
						>{t('devices.module.clear')}</button
					>
				</div>
			</div>
		{/if}
	{/if}
</div>

<ConfirmDialog
	bind:this={confirmSet}
	title={t('devices.module.confirm.title')}
	body={t('devices.module.confirm.body')}
	items={chosen ? [`${chosen.module} · ${chosen.family}`] : []}
	confirm={t('devices.module.set')}
	onconfirm={set}
/>

<ConfirmDialog
	bind:this={confirmClear}
	title={t('devices.module.clearConfirm.title')}
	body={t('devices.module.clearConfirm.body')}
	items={view?.module != null ? [`${view.module} · ${view.family}`] : []}
	confirm={t('devices.module.clear')}
	onconfirm={clear}
/>

<style>
	.module,
	.set {
		display: grid;
		gap: 0.5rem;
	}

	.note {
		margin: 0;
		color: var(--text-muted);
		font-size: var(--text-small-size);
	}

	.note.tone-fault {
		color: var(--status-fault-text);
	}

	.data {
		display: grid;
		gap: 0.3rem;
		margin: 0;
		font-size: var(--text-small-size);
	}

	.data div {
		display: flex;
		justify-content: space-between;
		gap: 1rem;
	}

	.data dt {
		color: var(--text-muted);
	}

	.data dd {
		margin: 0;
		text-align: right;
	}
</style>
