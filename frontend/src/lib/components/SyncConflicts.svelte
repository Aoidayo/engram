
<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { Dialog } from 'bits-ui';
  import { ArrowLeft, ArrowRight, ChevronDown, ChevronUp, Columns3, List, Redo2, Undo2, X } from '@lucide/svelte';
  import { apiClient, ApiClientError } from '../api';
  import { t } from '../i18n';
  import Button from './ui/Button.svelte';
  import Badge from './ui/Badge.svelte';
  import SyncConflictPreview from './SyncConflictPreview.svelte';
  import { diffSource } from './sync-conflict-diff';
  import { buttonVariants } from './ui/variants';

  type Conflict = {
    id: string | number; entity: string; entity_id: string;
    local_version: string; remote_version: string; local_payload: string; remote_payload: string;
    field_names?: Record<string, string>;
    preview_deck_id?: string;
    preview_types?: Record<string, { id: string; fields: Record<string, string> }>;
  };
  type Action = 'keep_local' | 'keep_remote' | 'merge';
  type Side = 'local' | 'remote';
  type Payload = Record<string, unknown>;
  type FieldValue = { html: string; markdown?: string };
  type Field = { id: string; key: string; note: boolean; changed: boolean; local: unknown; remote: unknown };
  type Edit = { source: Side | 'manual'; value: unknown; input?: string; field: Field };
  type Draft = Record<string, Edit>;
  type Selection = [number, number];
  type HistoryEntry = { field: string; before?: Edit; after: Edit; beforeCursor?: Selection; afterCursor?: Selection };
  type History = { undo: HistoryEntry[]; redo: HistoryEntry[] };

  let { deck, deckName, onresolved, onclose }: {
    deck?: string; deckName?: string; onresolved: () => void; onclose: () => void;
  } = $props();
  let rows = $state<Conflict[]>([]);
  let selectedID = $state<Conflict['id']>();
  let drafts = $state<Record<string, Draft>>({});
  let histories = $state<Record<string, History>>({});
  let preview = $state(false);
  let face = $state<'front' | 'back'>('front');
  let linked = $state(true);
  const pendingScroll = new WeakMap<HTMLElement, number>();
  const cursors = new WeakMap<HTMLTextAreaElement, Selection>();
  let phase = $state<Record<string, 'stale' | 'review' | 'ready'>>({});
  let loading = $state(true);
  let action = $state<Action>();
  let failure = $state('');
  let removalRequired = $state(false);
  let confirmRemoval = $state(false);
  let showAll = $state(false);
  let showRecords = $state(true);
  let phoneSide = $state<Side>('local');
  let activeField = $state('');
  let replacement = $state<{ field: Field; side: Side }>();
  let discard = $state(false);
  let scrollArea = $state<HTMLElement>();
  let closeButton = $state<HTMLElement>();

  const selected = $derived(rows.find(row => row.id === selectedID));
  const key = $derived(String(selectedID));
  const draft = $derived(drafts[key] ?? {});
  const edited = $derived(Object.keys(draft).length > 0);
  const history = $derived(histories[key]);
  const previewDraft = $derived.by(() => {
    if (!preview || !selected) return undefined;
    try { return mergePayload(); }
    catch { return undefined; }
  });
  const versions = $derived(selected ? { local: parse(selected.local_payload), remote: parse(selected.remote_payload) } : { local: {}, remote: {} });
  const base = $derived(versions.local.deleted ? versions.remote : versions.local);
  const fields = $derived.by(() => {
    const current = compare(versions.local, versions.remote);
    for (const edit of Object.values(draft)) {
      if (!current.some(field => field.id === edit.field.id)) {
        current.push({ ...edit.field, local: undefined, remote: undefined, changed: true });
      }
    }
    return current;
  });
  const sourceDiffs = $derived(new Map(compare(versions.local, versions.remote).map(field => [
    field.id, diffSource(sourceText(field.local, field.note) ?? '', sourceText(field.remote, field.note) ?? ''),
  ])));
  const differences = $derived(fields.filter(field => field.changed));
  const visible = $derived(fields.filter(field => field.changed || showAll || draft[field.id]));
  const activeIndex = $derived(differences.findIndex(field => field.id === activeField));
  const stale = $derived(phase[key] === 'stale');
  const review = $derived(phase[key] === 'review');
  const editingBlocked = $derived(loading || !!action || stale || !!replacement || discard);
  const blocked = $derived(loading || !!action || stale || review || !!replacement || discard || (removalRequired && !confirmRemoval));
  const sides = ['local', 'remote'] as const;

  function parse(raw: string): Payload {
    const data: unknown = JSON.parse(raw);
    if (!data || typeof data !== 'object' || Array.isArray(data)) throw new Error('Invalid conflict payload');
    return data as Payload;
  }

  function valueAt(payload: Payload, key: string, note: boolean): unknown {
    if (!note) return Object.hasOwn(payload, key) ? payload[key] : undefined;
    const html = payload.fields as Payload | undefined;
    const markdown = payload.markdown_fields as Payload | undefined;
    return html && Object.hasOwn(html, key) ? { html: html[key], markdown: markdown?.[key] } : undefined;
  }

  function compare(local: Payload, remote: Payload): Field[] {
    const keys = (a: object = {}, b: object = {}) => [...new Set([...Object.keys(a), ...Object.keys(b)])].sort();
    const fields = keys(local.fields as Payload | undefined, remote.fields as Payload | undefined);
    const meta = keys(local, remote).filter(key => key !== 'fields' && key !== 'markdown_fields');
    return [...fields.map(key => makeField(key, true)), ...meta.map(key => makeField(key, false))];

    function makeField(key: string, note: boolean): Field {
      const left = valueAt(local, key, note);
      const right = valueAt(remote, key, note);
      return { id: (note ? 'field:' : 'meta:') + key, key, note, local: left, remote: right,
        changed: JSON.stringify(left) !== JSON.stringify(right) };
    }
  }

  function plainText(value: string) {
    return value.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim();
  }

  function summary(row: Conflict) {
    for (const raw of [row.local_payload, row.remote_payload]) {
      const payload = parse(raw);
      if (typeof payload.name === 'string' && payload.name.trim()) return payload.name;
      const fields = (payload.fields as Payload | undefined) ?? {};
      const prompt = Object.keys(fields).find(id => ['front', 'text'].includes((row.field_names?.[id] ?? id).toLowerCase()));
      for (const value of [prompt ? fields[prompt] : undefined, ...Object.values(fields)]) {
        if (typeof value === 'string' && plainText(value)) return plainText(value).slice(0, 100);
      }
    }
    return row.entity_id;
  }

  async function locate(id: string, focus = false) {
    activeField = id;
    await tick();
    const target = Array.from(scrollArea?.querySelectorAll<HTMLElement>('[data-merge-field]') ?? [])
      .find(element => element.dataset.mergeField === id);
    if (id && target) {
      target.scrollIntoView?.({ block: 'start' });
      if (focus) target.focus({ preventScroll: true });
    } else if (scrollArea) scrollArea.scrollTop = 0;
  }

  function select(id?: Conflict['id']) {
    selectedID = id;
    failure = '';
    removalRequired = false;
    confirmRemoval = false;
    replacement = undefined;
    const item = rows.find(row => row.id === id);
    void locate(item ? compare(parse(item.local_payload), parse(item.remote_payload)).find(field => field.changed)?.id ?? '' : '');
  }

  function request<T>(path: string, body?: object) {
    return apiClient.request<T>(path, body ? { method: 'POST', body: JSON.stringify(body) } : undefined);
  }

  async function load(preferred = selectedID) {
    if (loading && rows.length) return;
    loading = true;
    failure = '';
    try {
      const result = deck
        ? await request<{ conflicts: Conflict[] }>('/api/v1/client/sync', { action: 'conflicts', deck })
        : await request<{ conflicts: Conflict[] }>('/api/v1/sync/conflicts');
      for (const row of result.conflicts) {
        parse(row.local_payload);
        parse(row.remote_payload);
        if (phase[String(row.id)] === 'stale') phase[String(row.id)] = 'review';
      }
      rows = result.conflicts;
      select(rows.find(row => row.id === preferred)?.id ?? rows[0]?.id);
    } catch {
      failure = 'sync_conflict.load_error';
    } finally {
      loading = false;
    }
  }

  function write(field: Field, edit: Edit, editor?: HTMLTextAreaElement) {
    if (editingBlocked) return;
    const entry: HistoryEntry = { field: field.id, before: draft[field.id], after: edit };
    if (editor) {
      entry.beforeCursor = cursors.get(editor);
      entry.afterCursor = [editor.selectionStart, editor.selectionEnd];
    }
    histories[key] = { undo: [...(history?.undo ?? []).slice(-39), entry], redo: [] };
    drafts[key] = { ...draft, [field.id]: edit };
    failure = '';
    activeField = field.id;
  }

  async function restore(direction: 'undo' | 'redo', editor?: HTMLTextAreaElement) {
    if (editingBlocked || preview || !history) return;
    const entry = history[direction].at(-1);
    if (!entry) return;
    const undo = direction === 'undo';
    histories[key] = undo
      ? { undo: history.undo.slice(0, -1), redo: [...history.redo, entry] }
      : { undo: [...history.undo, entry], redo: history.redo.slice(0, -1) };
    const next = { ...draft };
    const value = undo ? entry.before : entry.after;
    if (value) next[entry.field] = value;
    else delete next[entry.field];
    drafts[key] = next;
    failure = '';
    activeField = entry.field;
    if (editor?.dataset.mergeEditor === entry.field) {
      const top = editor.scrollTop;
      const selection = (undo ? entry.beforeCursor : entry.afterCursor) ?? [editor.selectionStart, editor.selectionEnd];
      await tick();
      if (editor.isConnected) {
        editor.setSelectionRange(...selection);
        editor.scrollTop = top;
      }
    }
  }

  function editKeydown(event: KeyboardEvent & { currentTarget: HTMLTextAreaElement }) {
    if (!(event.ctrlKey || event.metaKey) || event.altKey || event.isComposing) return;
    const letter = event.key.toLowerCase();
    if (letter !== 'z' && letter !== 'y') return;
    event.preventDefault();
    void restore(letter === 'y' || event.shiftKey ? 'redo' : 'undo', event.currentTarget);
  }

  function syncScroll(event: Event & { currentTarget: HTMLElement }) {
    const source = event.currentTarget;
    const expected = pendingScroll.get(source);
    pendingScroll.delete(source);
    if (expected === source.scrollTop || !linked) return;
    const range = source.scrollHeight - source.clientHeight;
    if (range <= 0) return;
    const fraction = source.scrollTop / range;
    const panes = source.closest('[data-merge-field]')?.querySelectorAll<HTMLElement>('[data-merge-scroll]');
    for (const target of panes ?? []) {
      if (target === source || !target.clientHeight) continue;
      const previous = target.scrollTop;
      target.scrollTop = fraction * (target.scrollHeight - target.clientHeight);
      if (target.scrollTop !== previous) pendingScroll.set(target, target.scrollTop);
    }
  }

  function take(field: Field, side: Side) {
    if (draft[field.id]?.source === 'manual') {
      replacement = { field, side };
      return;
    }
    write(field, { source: side, value: field[side], field });
  }

  function picked(field: Field) {
    const edit = draft[field.id];
    return edit ? edit.value : valueAt(base, field.key, field.note);
  }

  function format(field: Field) {
    return (picked(field) as FieldValue | undefined)?.markdown !== undefined ? 'Markdown' : field.note ? 'HTML' : 'JSON';
  }

  function editorValue(field: Field) {
    const edit = draft[field.id];
    if (edit?.source === 'manual') return edit.input ?? '';
    const value = picked(field);
    if (field.note) return sourceText(value, true) ?? '';
    return value === undefined ? '' : JSON.stringify(value, null, 2);
  }

  function mergePayload() {
    const payload: Payload = { ...base };
    for (const field of fields) {
      const edit = draft[field.id];
      if (!edit) continue;
      if (field.note) {
        let value = picked(field) as FieldValue | undefined;
        if (edit.source === 'manual') {
          const input = edit.input ?? '';
          value = value?.markdown !== undefined ? { html: value.html, markdown: input } : { html: input };
        }
        const html = { ...payload.fields as Payload | undefined };
        const markdown = { ...payload.markdown_fields as Payload | undefined };
        if (value) Object.defineProperty(html, field.key, { value: value.html, enumerable: true, configurable: true });
        else delete html[field.key];
        if (value?.markdown !== undefined) Object.defineProperty(markdown, field.key, { value: value.markdown, enumerable: true, configurable: true });
        else delete markdown[field.key];
        payload.fields = html;
        if (Object.keys(markdown).length) payload.markdown_fields = markdown;
        else delete payload.markdown_fields;
      } else {
        const value = edit.source === 'manual' ? (edit.input?.trim() ? JSON.parse(edit.input) : undefined) : edit.value;
        if (value === undefined) delete payload[field.key];
        else Object.defineProperty(payload, field.key, { value, enumerable: true, configurable: true });
      }
    }
    return payload;
  }

  async function resolve(choice: Action) {
    if (!selected || blocked || (choice === 'merge' && !edited)) return;
    const current = selected;
    action = choice;
    failure = '';
    try {
      let payload: Payload | undefined;
      if (choice === 'merge') {
        try { payload = mergePayload(); }
        catch {
          failure = 'sync_conflict.invalid_merge';
          return;
        }
      }
      const decision = { action: choice, expected_version: current.remote_version, payload, confirm_card_removal: confirmRemoval || undefined };
      if (deck) {
        await request('/api/v1/client/sync', {
          action: 'resolve_conflict', deck,
          resolution: { ...decision, id: current.id, expected_local_version: current.local_version },
        });
      } else {
        await request('/api/v1/sync/conflicts/' + current.id + '/resolve', decision);
      }
      const index = rows.indexOf(current);
      delete drafts[String(current.id)];
      delete histories[String(current.id)];
      delete phase[String(current.id)];
      rows = rows.filter(row => row.id !== current.id);
      select(rows[Math.min(index, rows.length - 1)]?.id);
      onresolved();
      await load();
    } catch (error) {
      const code = error instanceof ApiClientError ? error.code : '';
      removalRequired = code === 'card_removal_unconfirmed';
      confirmRemoval = false;
      if (code === 'version_conflict') phase[String(current.id)] = 'stale';
      else if (removalRequired) failure = 'sync_conflict.card_removal';
      else if (code === 'note_type_in_use' || code === 'note_type_purge_unconfirmed') failure = 'sync_conflict.type_references';
      else if (error instanceof ApiClientError && error.status === 400) failure = 'sync_conflict.invalid_choice';
      else failure = 'sync_conflict.resolve_error';
    } finally {
      action = undefined;
    }
  }

  function requestClose() {
    if (action) return;
    if (Object.values(drafts).some(draft => Object.keys(draft).length > 0)) {
      discard = true;
      return;
    }
    onclose();
  }

  function label(field: Field) {
    if (field.note) return selected?.field_names?.[field.key] ?? field.key;
    const labels: Record<string, string> = {
      note_type_id: 'sync_conflict.note_type', name: 'sync_conflict.name', config: 'sync_conflict.config',
      tags: 'sync_conflict.tags', source_url: 'sync_conflict.source_url', extra: 'sync_conflict.extra', deleted: 'sync_conflict.deleted',
    };
    return Object.hasOwn(labels, field.key) ? $t(labels[field.key]!) : field.key;
  }

  function sourceText(value: unknown, note: boolean): string | undefined {
    if (value === undefined) return undefined;
    if (note) {
      const pair = value as FieldValue;
      return pair.markdown ?? pair.html;
    }
    return typeof value === 'string' ? value : JSON.stringify(value, null, 2);
  }

  onMount(() => { void load(); });
</script>

<Dialog.Root open>
  <Dialog.Portal>
    <Dialog.Overlay class="fixed inset-0 z-50 bg-overlay backdrop-blur-[2px]" />
    <Dialog.Content data-testid="sync-conflict-dialog" class="workspace fixed inset-2 z-50 flex flex-col overflow-hidden rounded-xl border border-border bg-popover text-foreground shadow-2xl sm:inset-4"
      onEscapeKeydown={event => { event.preventDefault(); if (discard) discard = false; else if (replacement) replacement = undefined; else requestClose(); }}
      onInteractOutside={event => event.preventDefault()}
      onCloseAutoFocus={event => event.preventDefault()}
      onOpenAutoFocus={event => { event.preventDefault(); closeButton?.focus(); }}>
      <header class="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b border-border bg-popover px-3 py-2 sm:px-4">
        <div class="min-w-0 flex-1">
          <Dialog.Title class="text-base font-semibold">{$t('sync_conflict.title')}</Dialog.Title>
          {#if deckName || selected}
            <p class="truncate text-xs text-muted-foreground">{[deckName, selected && summary(selected)].filter(Boolean).join(' · ')}</p>
          {/if}
        </div>
        <span class="text-xs tabular-nums text-muted-foreground">{$t('sync_conflict.count', { count: rows.length })}</span>
        <button bind:this={closeButton} type="button" class={buttonVariants({ variant: 'ghost', size: 'icon' })}
          aria-label={$t('sync_conflict.close')} title={$t('sync_conflict.close')} disabled={!!action} onclick={requestClose}>
          <X class="size-4" aria-hidden="true" />
        </button>
      </header>
      <div class="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-border bg-muted/35 px-3 py-1.5 sm:px-4">
        <Button size="icon" variant="ghost" label={$t('sync_conflict.records')} title={$t('sync_conflict.records')}
          ariaExpanded={showRecords} onclick={() => { showRecords = !showRecords; }}>
          <List class="size-4" aria-hidden="true" />
        </Button>
        {#if selected}
          <button type="button" class={buttonVariants({ variant: preview ? 'outline' : 'ghost', size: 'sm' })}
            aria-pressed={preview} onclick={() => { preview = !preview; }}>{$t('sync_conflict.preview')}</button>
          {#if preview}
            <select aria-label={$t('sync_conflict.preview_face')} bind:value={face}
              class="rounded-md border border-input bg-background px-2 py-1 text-sm">
              <option value="front">{$t('sync_conflict.preview_front')}</option>
              <option value="back">{$t('sync_conflict.preview_back')}</option>
            </select>
          {:else}
          <div class="flex items-center rounded-md border border-border bg-popover">
            <Button size="icon" variant="ghost" label={$t('sync_conflict.previous')} title={$t('sync_conflict.previous')}
              disabled={activeIndex <= 0} onclick={() => locate(differences[activeIndex - 1]!.id, true)}><ChevronUp class="size-4" aria-hidden="true" /></Button>
            <span class="min-w-12 text-center text-xs tabular-nums text-muted-foreground" aria-live="polite">
              {$t('sync_conflict.position', { current: activeIndex + 1, count: differences.length })}
            </span>
            <Button size="icon" variant="ghost" label={$t('sync_conflict.next')} title={$t('sync_conflict.next')}
              disabled={activeIndex >= differences.length - 1} onclick={() => locate(differences[activeIndex + 1]!.id, true)}><ChevronDown class="size-4" aria-hidden="true" /></Button>
          </div>
          <Button size="sm" variant="ghost" ariaExpanded={showAll} onclick={() => { showAll = !showAll; }}>
            {$t(showAll ? 'sync_conflict.hide_equal' : 'sync_conflict.show_equal')}
          </Button>
          <button type="button" class={buttonVariants({ variant: linked ? 'outline' : 'ghost', size: 'sm' })}
            aria-pressed={linked} onclick={() => { linked = !linked; }}>{$t('sync_conflict.link_scroll')}</button>
          <Button size="icon" variant="ghost" label={$t('sync_conflict.undo')} title={$t('sync_conflict.undo')}
            disabled={editingBlocked || !history?.undo.length} onclick={() => restore('undo')}><Undo2 class="size-4" aria-hidden="true" /></Button>
          <Button size="icon" variant="ghost" label={$t('sync_conflict.redo')} title={$t('sync_conflict.redo')}
            disabled={editingBlocked || !history?.redo.length} onclick={() => restore('redo')}><Redo2 class="size-4" aria-hidden="true" /></Button>
          {/if}
          <div class="side-toggle ml-auto flex gap-1" role="group" aria-label={$t('sync_conflict.compare_side')}>
            {#each sides as side}
              <button type="button" class={buttonVariants({ variant: phoneSide === side ? 'outline' : 'ghost', size: 'xs' })}
                aria-pressed={phoneSide === side} onclick={() => { phoneSide = side; }}>{$t('sync_conflict.' + side)}</button>
            {/each}
          </div>
        {/if}
      </div>
      {#if failure || stale || review || replacement || discard}
        <div class="flex shrink-0 flex-wrap items-center gap-2 border-b border-border bg-muted/55 px-4 py-2 text-sm">
          {#if discard}
            <p role="alert" class="mr-auto">{$t('sync_conflict.discard_prompt')}</p>
            <Button size="sm" variant="outline" onclick={() => { discard = false; }} >{$t('sync_conflict.continue_editing')}</Button>
            <Button size="sm" variant="danger" onclick={onclose}>{$t('sync_conflict.discard')}</Button>
          {:else if replacement}
            <p role="alert" class="mr-auto">{$t('sync_conflict.replace_prompt', { field: label(replacement.field) })}</p>
            <Button size="sm" variant="outline" onclick={() => { replacement = undefined; }} >{$t('sync_conflict.continue_editing')}</Button>
            <Button size="sm" onclick={() => { const pending = replacement; replacement = undefined; if (pending) write(pending.field, { source: pending.side, value: pending.field[pending.side], field: pending.field }); }}>
              {$t('sync_conflict.replace')}
            </Button>
          {:else if stale || review}
            <p role="alert" class="mr-auto">{$t(stale ? 'sync_conflict.stale' : 'sync_conflict.review_versions')}</p>
            {#if stale}<Button size="sm" variant="outline" loading={loading} onclick={() => load()}>{$t('decks.retry')}</Button>
            {:else}<Button size="sm" variant="outline" onclick={() => { phase[key] = 'ready'; }} >{$t('sync_conflict.confirm_versions')}</Button>{/if}
            {#if failure}<span class="text-xs text-destructive">{$t(failure)}</span>{/if}
          {:else}
            <p role="alert" class="mr-auto text-destructive">{$t(failure)}</p>
            {#if failure === 'sync_conflict.load_error'}
              <Button size="sm" variant="outline" loading={loading} onclick={() => load()}>{$t('decks.retry')}</Button>
            {/if}
          {/if}
        </div>
      {/if}
      <div class="workbody flex min-h-0 flex-1 overflow-hidden">
        {#if showRecords && rows.length}
          <nav aria-label={$t('sync_conflict.records')} class="record-list shrink-0 overflow-auto bg-muted/25 p-2">
            {#each rows as row (row.id)}
              <button type="button" aria-current={row.id === selectedID ? 'true' : undefined}
                class="record block rounded-md border border-transparent px-2.5 py-2 text-left hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring"
                title={summary(row)} disabled={loading || !!action || discard} onclick={() => select(row.id)}>
                <span class="flex items-center gap-2 text-xs text-muted-foreground">
                  {$t(row.entity === 'note_type' ? 'sync_conflict.note_type' : 'sync_conflict.note')}
                  {#if Object.keys(drafts[String(row.id)] ?? {}).length}<Badge variant="info">{$t('sync_conflict.draft')}</Badge>{/if}
                </span>
                <span class="block truncate text-sm font-medium">{summary(row)}</span>
              </button>
            {/each}
          </nav>
        {/if}
        <main class="flex min-h-0 min-w-0 flex-1 flex-col bg-background" aria-busy={loading || !!action}>
          {#if selected}
            <div class="panes shrink-0 border-b border-border bg-muted/45 text-sm font-semibold" data-side={phoneSide}>
              <div class="local border-border px-3 py-2.5">{$t('sync_conflict.local')}</div>
              <div class="result border-border bg-popover px-3 py-2.5">{$t('sync_conflict.merge_result')}</div>
              <div class="remote border-border px-3 py-2.5">{$t('sync_conflict.remote')}</div>
            </div>
            {#if preview}
              <div class="min-h-0 flex-1 overflow-auto">
                <p class="border-b border-border bg-muted/25 px-3 py-2 text-xs text-muted-foreground">
                  {$t(selected.entity === 'note_type' ? 'sync_conflict.preview_type_hint' : 'sync_conflict.preview_hint')}
                </p>
                {#key selectedID}
                  <div class="panes min-h-full" data-side={phoneSide}>
                    {#each (['local', 'result', 'remote'] as const) as column}
                      <div class={column + ' min-w-0 p-2.5'} data-testid={'sync-conflict-preview-' + column}>
                        <SyncConflictPreview deckID={selected.preview_deck_id} entity={selected.entity}
                          targets={selected.preview_types} replica={!!deck} {face}
                          title={$t(column === 'result' ? 'sync_conflict.merge_result' : 'sync_conflict.' + column)}
                          payload={column === 'result' ? previewDraft : versions[column]} />
                      </div>
                    {/each}
                  </div>
                {/key}
              </div>
            {/if}
            <div class="min-h-0 flex-1 overflow-auto scroll-smooth motion-reduce:scroll-auto" class:hidden={preview} bind:this={scrollArea}>
              {#each visible as field (field.id)}
                <section tabindex="-1" data-merge-field={field.id} aria-label={label(field)}
                  class="border-b border-border focus-visible:outline-2 focus-visible:outline-inset focus-visible:outline-ring">
                  <div class="flex flex-wrap items-center gap-2 border-b border-border bg-muted/55 px-3 py-1.5 text-xs">
                    <span class="font-semibold">{label(field)}</span>
                    {#if field.changed}<span class="rounded bg-brand-soft px-1.5 py-0.5 text-brand">{$t('sync_conflict.changed')}</span>{/if}
                    {#if draft[field.id]}
                      <span class="ml-auto text-muted-foreground">{$t('sync_conflict.source_' + draft[field.id]?.source)}</span>
                    {/if}
                  </div>
                  <div class="panes" data-side={phoneSide}>
                    {#each sides as side}
                      <div class={side + ' min-w-0 bg-muted/20 p-2.5'} data-testid={'sync-conflict-' + side}>
                        <div class="mb-1 flex min-h-7 items-center gap-2" class:flex-row-reverse={side === 'local'}>
                          {#if field.changed && field.id !== 'meta:deleted' && !versions[side].deleted}
                            {@const takeLabel = $t('sync_conflict.copy_' + side, { field: label(field) })}
                            <Button variant="ghost" size="icon" class="size-7 border border-border bg-popover"
                              label={takeLabel} title={takeLabel} disabled={loading || !!action || stale || !!replacement || discard}
                              onclick={() => take(field, side)}>
                              {#if side === 'local'}<ArrowRight class="size-4" aria-hidden="true" />{:else}<ArrowLeft class="size-4" aria-hidden="true" />{/if}
                            </Button>
                          {/if}
                          {#if field.note && field[side] !== undefined}
                            <span class="text-xs text-muted-foreground">{(field[side] as FieldValue)?.markdown !== undefined ? 'Markdown' : 'HTML'}</span>
                          {/if}
                        </div>
                        {#if versions[side].deleted}
                          <p class="rounded-md bg-destructive-soft p-2 text-xs text-destructive-foreground">{$t('sync_conflict.deleted_side')}</p>
                        {:else if field.id === 'meta:deleted'}
                          <p class="p-2 text-xs text-muted-foreground">{$t('sync_conflict.available_side')}</p>
                        {:else if field[side] === undefined || sourceText(field[side], field.note) === ''}
                          <p class="p-2 text-xs text-muted-foreground">{$t(field[side] === undefined ? 'sync_conflict.absent' : 'sync_conflict.empty_value')}</p>
                        {:else}
                          {@const sourceLines = sourceDiffs.get(field.id)?.[side === 'local' ? 0 : 1] ?? []}
                          <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users need to scroll long read-only source.) -->
                          <pre tabindex="0" aria-label={label(field)} data-merge-scroll onscroll={syncScroll} class="source max-h-64 overflow-auto rounded-md border border-border bg-background px-2 py-1 font-mono text-xs leading-relaxed">{#each sourceLines as line, index}<span class="source-line" class:changed-line={line.differs}><span aria-hidden="true" class="line-number" data-number={index + 1}></span>{line.before}{#if line.changed}<mark>{line.changed}</mark>{/if}{line.after}</span>{#if index < sourceLines.length - 1}{'\n'}{/if}{/each}</pre>
                        {/if}
                      </div>
                    {/each}
                    <div class="result min-w-0 border-border bg-popover p-2.5">
                      {#if field.id === 'meta:deleted'}
                        <p class="rounded-md border border-border bg-muted/50 p-2 text-xs text-muted-foreground">{$t('sync_conflict.delete_choice')}</p>
                      {:else}
                        <label class="block">
                          <span class="mb-1 flex min-h-7 items-center text-xs text-muted-foreground">{format(field)}</span>
                          <textarea class="min-h-22 w-full resize-y rounded-md border border-input bg-background p-2 font-mono text-xs leading-relaxed focus-visible:border-ring focus-visible:outline-2 focus-visible:outline-ring/35"
                            aria-label={$t('sync_conflict.edit_field', { field: label(field) })} data-testid="sync-conflict-merge"
                            value={editorValue(field)}
                            placeholder={$t(sourceText(picked(field), field.note) === '' ? 'sync_conflict.empty_value' : 'sync_conflict.absent')}
                            spellcheck="false" disabled={editingBlocked} data-merge-scroll data-merge-editor={field.id}
                            onscroll={syncScroll} onkeydown={editKeydown}
                            onbeforeinput={event => cursors.set(event.currentTarget, [event.currentTarget.selectionStart, event.currentTarget.selectionEnd])}
                            oninput={event => write(field, { source: 'manual', value: picked(field), field, input: event.currentTarget.value }, event.currentTarget)}></textarea>
                        </label>
                      {/if}
                    </div>
                  </div>
                </section>
              {:else}
                <p class="p-5 text-sm text-muted-foreground">{$t('sync_conflict.equal')}</p>
              {/each}
            </div>
          {:else if loading}
            <p role="status" class="p-5 text-sm text-muted-foreground">{$t('sync_conflict.loading')}</p>
          {:else if !failure}
            <div class="m-auto p-6 text-center">
              <Columns3 class="mx-auto mb-3 size-6 text-muted-foreground" aria-hidden="true" />
              <p class="text-sm text-muted-foreground">{$t('sync_conflict.empty')}</p>
            </div>
          {/if}
        </main>
      </div>
      {#if selected}
        <footer class="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border bg-popover px-3 py-2 sm:px-4">
          {#if removalRequired}
            <label class="mr-auto flex items-center gap-2 text-xs">
              <input type="checkbox" bind:checked={confirmRemoval} />
              {$t('sync_conflict.confirm_card_removal')}
            </label>
          {:else if edited || loading || action}
            <span class="mr-auto text-xs text-muted-foreground" role="status">
              {$t(action ? 'sync_conflict.submitting' : loading ? 'sync_conflict.loading' : 'sync_conflict.draft')}
            </span>
          {/if}
          <Button size="sm" variant="outline" disabled={blocked} loading={action === 'keep_local'}
            onclick={() => resolve('keep_local')}>{$t('sync_conflict.keep_local')}</Button>
          <Button size="sm" variant="outline" disabled={blocked} loading={action === 'keep_remote'}
            onclick={() => resolve('keep_remote')}>{$t('sync_conflict.keep_remote')}</Button>
          <Button size="sm" disabled={!edited || blocked} loading={action === 'merge'}
            onclick={() => resolve('merge')}>{$t('sync_conflict.save_merge')}</Button>
        </footer>
      {/if}
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  .record-list { width: 13rem; border-inline-end: 1px solid var(--color-border); }
  .record { width: 100%; }
  .record[aria-current="true"] { background: var(--color-selected); border-color: var(--color-border); }
  .panes {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr) minmax(0, 1fr);
    grid-template-areas: "local result remote";
  }
  .local { grid-area: local; }
  .result { grid-area: result; border-inline-width: 1px; }
  .remote { grid-area: remote; }
  .side-toggle { display: none; }
  .source { white-space: pre-wrap; overflow-wrap: anywhere; }
  .changed-line { background: var(--color-brand-soft); }
  .line-number { display: inline-block; min-width: 4ch; user-select: none; color: var(--color-muted-foreground); }
  .line-number::before { content: attr(data-number); }
  .changed-line .line-number { color: var(--color-brand); font-weight: 700; }
  mark { color: inherit; background: color-mix(in srgb, var(--color-brand) 24%, var(--color-background)); text-decoration: underline; }
  @media (max-width: 850px) {
    .workbody { flex-direction: column; }
    .record-list { display: flex; gap: 0.25rem; width: auto; border-inline-end: 0; border-bottom: 1px solid var(--color-border); }
    .record { flex: 0 0 auto; max-width: min(15rem, 60vw); }
    .side-toggle { display: flex; }
    .panes { grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr); }
    .panes[data-side="local"] { grid-template-areas: "local result"; }
    .panes[data-side="local"] > .remote, .panes[data-side="remote"] > .local { display: none; }
    .panes[data-side="remote"] { grid-template-areas: "result remote"; }
    .result { border-inline-end-width: 0; }
    .panes[data-side="remote"] .result { border-inline-start-width: 0; border-inline-end-width: 1px; }
  }
</style>
