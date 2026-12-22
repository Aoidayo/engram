<script lang="ts">
  import { CloudDownload } from '@lucide/svelte';
  import { apiClient } from '../api';
  import { t } from '../i18n';
  import Button from './ui/Button.svelte';
  import Dialog from './ui/Dialog.svelte';
  import { refreshSidebarDecks } from './shell/sidebar';
  import { replaceAddress, routeStore } from '../router';

  let { refresh, localDeckIDs }: { refresh: () => Promise<void>; localDeckIDs?: ReadonlySet<string> } = $props();
  import { autoState, configureSync, deckReports, manualSyncTargets, rememberReplicas, replicaDecks, runManualSync, syncRequest, type RemoteDeck } from '../client-sync';
  let selected = $state<string[]>([]);
  let busy = $state(false);
  let useKey = $state(false);
  let username = $state('');
  let password = $state('');
  let code = $state('');
  let saved = $state(false);
  let device = $state(false);
  let editing = $state(false);
  let running = $derived(busy || $autoState.status === 'busy' || $manualSyncTargets.length > 0);
  let open = $state(new URLSearchParams(location.search).get('sync') === '1');
  // The sidebar sync entry is the only way to open this dialog. Following it while already on
  // /decks only updates the query string (the view is not rebuilt), so mirror that query here.
  $effect(() => {
    if ($routeStore.query.sync === '1') open = true;
  });
  let address = $state(localStorage.getItem('engram.sync.address') ?? '');
  let key = $state('');
  let allowHTTP = $state(false);
  let insecure = $derived(/^http:/i.test(address.trim()));
  let remoteDecks = $state<RemoteDeck[]>([]);
  let listed = $state(false);
  const decks = $derived(remoteDecks.map((deck) =>
    localDeckIDs && deck.local_id && !localDeckIDs.has(deck.local_id)
      ? { ...deck, downloaded: false }
      : deck,
  ));
  const selectedDownloads = $derived(selected.filter((id) => decks.some((deck) => deck.id === id && deck.downloaded)));
  const manualTargets = $derived(listed ? selectedDownloads : $autoState.selected);
  let downloading = $state('');
  let hasSaved = $derived(!editing && Boolean($autoState.address));
  $effect(() => {
    const stored = $autoState.address;
    if (stored && !editing) { address = stored; saved = true; }
  });

  let status = $state('');
  let failed = $state(false);
  const input = 'mt-1.5 h-10 w-full rounded-md border border-border bg-background px-3 text-sm outline-none focus:ring-2 focus:ring-ring';

  function reset() {
    saved = false;
    selected = [];
    device = false;
    remoteDecks = [];
    listed = false;
    status = '';
    failed = false;
  }

  function changeConnection() {
    editing = true;
    reset();
    key = password = code = '';
  }

  function clearSyncParam() {
    const params = new URLSearchParams(location.search);
    if (params.get('sync') !== '1') return;
    params.delete('sync');
    const query = params.toString();
    replaceAddress(location.pathname + (query ? `?${query}` : ''));
  }

  async function sync(deck = '', action = '') {
    const reuse = saved || action === 'saved';
    if (running || (!reuse && action !== 'forget' && ((useKey && !key.trim()) || (insecure && !allowHTTP)))) return;
    busy = true;
    downloading = deck;
    if (deck) selected = selected.filter((id) => id !== deck);
    failed = false;
    status = $t('client.busy');
    try {
      const login = !reuse && !action && !useKey && !device;
      const result = await syncRequest(action === 'forget' ? {action} : reuse ? { action: action === 'save' ? 'save_saved' : 'saved', deck, selected: selectedDownloads } : {
        address: address.trim(), allowHTTP, deck, selected: selectedDownloads,
        ...(login ? { action: 'login', username: username.trim(), password, code } : { action, device, key: key.trim() }),
      });
      if (login) {
        code = '';
        if (['totp', 'login_failed', 'key_cleanup_failed'].includes(result.status)) {
          failed = true; status = $t(`client.${result.status}`); return;
        }
        device = true; password = '';
      }
      if (action === 'forget' || action === 'save') {
        if (['enabled', 'disabled', 'connected'].includes(result.status)) {
          configureSync(result);
          if (action === 'forget') { reset(); editing = false; key = password = code = ''; }
        }
        status = $t(`client.${result.status}`);
        return;
      }
      if (reuse) {
        if (!saved) reset();
        saved = true; address = $autoState.address; key = password = code = '';
      }
      if (!reuse && result.status !== 'account') {
        configureSync({ ...result, status: 'connected', selected: [], address: address.trim() });
        editing = false; saved = true; address = $autoState.address; key = password = code = '';
      }
      if (result.status !== 'account') localStorage.setItem('engram.sync.address', address.trim());
      remoteDecks = result.decks ?? [];
      rememberReplicas(result.decks);
      listed = result.decks !== null;
      if (!deck) selected = decks.filter(d => d.downloaded && $autoState.address === address.trim() && $autoState.selected.includes(d.id)).map(d => d.id);
      failed = result.Conflicts > 0 || result.status === 'account';
      status = result.status === 'synced'
        ? $t('client.synced', { p: result.Pulled, s: result.Pushed, c: result.Conflicts })
        : $t(`client.${result.status}`);
      if (result.ContentOnly) status += $t('client.contentonly');
      if (deck) await Promise.allSettled([refresh(), refreshSidebarDecks(apiClient, true)]);
    } catch {
      failed = true;
      status = $t('client.failed');
    } finally { busy = false; downloading = ''; }
  }

  async function syncNow() {
    if (!hasSaved || running || !manualTargets.length) return;
    busy = true;
    failed = false;
    status = $t('client.busy');
    try {
      const result = await runManualSync(manualTargets);
      const incomplete = result.reports?.filter(report => ['skipped', 'pending', 'failed'].includes(report.status)).length ?? 0;
      failed = result.status !== 'synced' || result.Conflicts > 0 || incomplete > 0;
      status = result.status === 'synced'
        ? $t('client.synced', { p: result.Pulled, s: result.Pushed, c: result.Conflicts + incomplete })
        : $t(`client.${result.status}`);
    } catch {
      failed = true;
      status = $t('client.failed');
    } finally {
      busy = false;
    }
  }

  const latestReports = $derived(new Map($deckReports.map(report => [report.id, report])));
  const overall = $derived.by(() => {
    const state = $autoState;
    if ($manualSyncTargets.length) return $t('client.syncing');
    if (!hasSaved) return '';
    if (state.selected.length && ['busy', 'offline', 'limited', 'reauthorize', 'vault_error', 'failed'].includes(state.status)) {
      return $t(state.status === 'busy' ? 'client.syncing' : `client.${state.status}`);
    }
    const replicas = $replicaDecks.filter(deck => !localDeckIDs || (deck.local_id && localDeckIDs.has(deck.local_id)));
    const outcomes = replicas.map(deck => latestReports.get(deck.id));
    if (outcomes.some(report => report?.status === 'failed')) return $t('client.deck_failed');
    const conflicts = outcomes.reduce((total, report) => total + (report?.conflicts ?? 0), 0);
    if (conflicts) return $t('client.conflicts', { c: conflicts });
    const complete = outcomes.filter(report => report?.status === 'complete').length;
    if (replicas.length) return $t('client.sync_summary', { complete, total: replicas.length });
    return state.selected.length ? $t(`client.${state.status}`, { c: state.conflicts }) : $t('client.connected');
  });
</script>

<Button variant="ghost" testId="deck-list-sync" title={$autoState.last} onclick={() => { open = true; }}>
  {$t('client.sync')}
  {#if overall}<span class="text-xs text-muted-foreground" role="status">{overall}</span>{/if}
</Button>
<Dialog bind:open onOpenChange={(next) => { if (!next) clearSyncParam(); }} title={$t('client.sync_title')} description={$t('client.remote-help')} size="lg">
  {#if $autoState.selected.length}
    <div class="mt-3 rounded-lg bg-muted p-3 text-sm">
      <p class="break-all">{$autoState.address} · {$t('client.active', { count: $autoState.selected.length })}</p>
      <p role="status">{$t(`client.${$autoState.status}`, { c: $autoState.conflicts })}</p>
      {#if $autoState.last}<p class="text-xs text-muted-foreground">{$t('client.last', { time: $autoState.last })}</p>{/if}
      <div class="mt-2 flex flex-wrap gap-2">
        <Button disabled={running || editing || !manualTargets.length} onclick={() => syncNow()}>{$t('client.now')}</Button>
        <Button variant="outline" disabled={running} onclick={() => sync('', 'saved')}>{$t('client.manage')}</Button>
        <Button variant="outline" disabled={running} onclick={() => sync('', 'forget')}>{$t('client.forget')}</Button>
      </div>
    </div>
  {:else if hasSaved}
    <div class="mt-3 rounded-lg bg-muted p-3 text-sm">
      <p class="break-all">{$autoState.address} · {$t('client.connected')}</p>
      <p class="mt-1 text-xs text-muted-foreground">{$t('client.connection_saved')}</p>
      <div class="mt-2 flex flex-wrap gap-2">
        <Button disabled={running} onclick={() => sync('', 'saved')}>{$t('client.list_saved')}</Button>
        <Button variant={manualTargets.length ? 'primary' : 'outline'} disabled={running || !manualTargets.length} onclick={() => syncNow()}>{$t('client.now')}</Button>
        <Button variant="outline" disabled={running} onclick={() => sync('', 'forget')}>{$t('client.forget')}</Button>
      </div>
    </div>
  {:else if $autoState.status === 'vault_error'}
    <p role="alert">{$t('client.vault_error')}</p>
  {/if}
  {#if saved || hasSaved}
    <Button variant="ghost" disabled={running} onclick={changeConnection}>{$t('client.switch')}</Button>
  {:else}
  <form class="mt-4 space-y-3 text-sm" onsubmit={(event) => { event.preventDefault(); void sync(); }}>
    <label class="block">{$t('client.remote-label')}
      <input class={input} type="url" placeholder="https://engram.example.com" required disabled={running} bind:value={address}
        oninput={() => { key = password = code = ''; allowHTTP = false; reset(); }} />
    </label>
    <label class="flex items-center gap-2"><input type="checkbox" disabled={running} bind:checked={useKey} onchange={() => { key = password = code = ''; reset(); }} />{$t('client.use_key')}</label>
    {#if !useKey}
      <label class="block">{$t('client.username')}<input class={input} required disabled={running} autocomplete="off" bind:value={username} oninput={() => {password = code = ''; reset();}} /></label>
      {#if !device}
        <label class="block">{$t('client.password')}<input type="password" class={input} required disabled={running} autocomplete="off" bind:value={password} /></label>
        <label class="block">{$t('client.code')}<input class={input} disabled={running} autocomplete="one-time-code" bind:value={code} /></label>
        <p class="text-xs text-muted-foreground">{$t('client.issue')}</p>
      {/if}
    {:else}
    <label class="block">{$t('client.key')}
      <input class={input} type="password" autocomplete="off" required disabled={running} bind:value={key} oninput={reset} />
    </label>
    {/if}
    {#if insecure}
      <label class="flex items-start gap-2 text-xs leading-5 text-destructive">
        <input class="mt-1" type="checkbox" required disabled={running} bind:checked={allowHTTP} onchange={reset} />{$t('client.http-warning-text')}
      </label>
    {/if}
    <Button type="submit" disabled={running}>{!useKey && !device ? $t('client.login') : $t('client.connect')}</Button>
    {#if editing && $autoState.address}
      <Button type="button" variant="ghost" disabled={running} onclick={() => { editing = false; reset(); }}>{$t('client.cancel_switch')}</Button>
    {/if}
  </form>
  {/if}
  <p role="status" class="mt-3 text-sm {failed ? 'text-destructive' : 'text-muted-foreground'}">{status}</p>
  {#each decks as deck (deck.id)}
    {@const report = latestReports.get(deck.id)}
    <div class="mt-3 flex items-center justify-between gap-3 border-t border-border pt-3 text-sm">
      <label class="flex min-w-0 items-center gap-2">
        {#if deck.downloaded}<input type="checkbox" bind:group={selected} value={deck.id} disabled={running} aria-label={$t('client.select', { name: deck.name })} />{/if}
        <span class="truncate" title={deck.name}>{deck.name}</span>
      </label>
      {#if deck.downloaded}
        <div class="min-w-0 text-right text-xs text-muted-foreground" role="status">
          {#if report}
            <div class={report.status === 'conflicts' || report.status === 'failed' ? 'text-destructive' : ''}>{$t(`client.deck_${report.status}`, { c: report.conflicts, p: report.pending, s: report.skipped })}</div>
            {#if report.reason}<div>{$t(`client.reason_${report.reason}`)}</div>{/if}
          {:else if !deck.native}<span>{$t('client.reason_legacy')}</span>
          {:else if $autoState.selected.includes(deck.id)}<span>{$t('client.pending')}</span>
          {:else}<span>{$t('client.saved')}</span>{/if}
        </div>
      {:else}
        <Button variant="outline" disabled={running} onclick={() => sync(deck.id)}>
          <CloudDownload class="size-4" />{downloading === deck.id ? $t('client.busy') : $t('client.download')}
        </Button>
      {/if}
    </div>
  {/each}
  {#if listed && (decks.some(d => d.downloaded) || $autoState.selected.length)}
    <p class="my-3 text-xs text-muted-foreground">{$t('client.auto_help')}</p>
    <Button disabled={running} onclick={() => sync('', 'save')}>{$t(selectedDownloads.length ? 'client.enable' : 'client.save_scope')}</Button>
  {/if}
</Dialog>
