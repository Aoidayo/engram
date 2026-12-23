
<script lang="ts">
  import { onMount } from 'svelte';
  import { ArrowLeft, ArrowRight } from '@lucide/svelte';
  import { apiClient, ApiClientError } from '../api';
  import { t } from '../i18n';
  import Dialog from './ui/Dialog.svelte';
  import Button from './ui/Button.svelte';

  type Conflict = {
    id: string | number; entity: string; entity_id: string;
    local_version: string; remote_version: string; local_payload: string; remote_payload: string;
    field_names?: Record<string, string>;
  };
  type Action = 'keep_local' | 'keep_remote' | 'merge';
  type Payload = Record<string, unknown>;
  type Difference = { key: string; field: boolean; local: unknown; remote: unknown };

  let { deck, onresolved, onclose }: { deck?: string; onresolved: () => void; onclose: () => void } = $props();
  let rows = $state<Conflict[]>([]);
  let selected = $state<Conflict>();
  let editing = $state(false);
  let draft = $state('');
  let metadataEdits = $state<Record<string, string>>({});
  let loading = $state(false);
  let action = $state<Action>();
  let failure = $state('');
  let stale = $state(false);
  let removalRequired = $state(false);
  let confirmRemoval = $state(false);
  const differences = $derived(selected ? compare(parse(selected.local_payload), parse(selected.remote_payload)) : []);
  const merged = $derived(draft ? parse(draft) : {});

  function parse(raw: string): Payload {
    const data: unknown = JSON.parse(raw);
    if (!data || typeof data !== 'object' || Array.isArray(data)) throw new Error('Invalid conflict payload');
    return data as Payload;
  }

  function compare(local: Payload, remote: Payload): Difference[] {
    const left = local.fields as Payload | undefined;
    const right = remote.fields as Payload | undefined;
    const leftMarkdown = local.markdown_fields as Payload | undefined;
    const rightMarkdown = remote.markdown_fields as Payload | undefined;
    const fields = [...new Set([...Object.keys(left ?? {}), ...Object.keys(right ?? {})])].sort();
    const pair = (html: unknown, markdown: unknown) => html === undefined ? undefined : { html, markdown };
    const rest = [...new Set([...Object.keys(local), ...Object.keys(remote)])]
      .filter(key => key !== 'fields' && key !== 'markdown_fields').sort();
    return [
      ...fields.map(key => ({ key, field: true, local: pair(left?.[key], leftMarkdown?.[key]), remote: pair(right?.[key], rightMarkdown?.[key]) })),
      ...rest.map(key => ({ key, field: false, local: local[key], remote: remote[key] })),
    ].filter(({ local, remote }) => JSON.stringify(local) !== JSON.stringify(remote));
  }

  function setSelection(row?: Conflict) {
    selected = row;
    editing = false;
    metadataEdits = {};
    stale = false;
    removalRequired = false;
    confirmRemoval = false;
    failure = '';
    if (row) {
      const local = parse(row.local_payload);
      const remote = parse(row.remote_payload);
      draft = JSON.stringify(local.deleted && !remote.deleted ? remote : local, null, 2);
    }
  }

  function request<T>(path: string, body?: object) {
    return apiClient.request<T>(path, body ? { method: 'POST', body: JSON.stringify(body) } : undefined);
  }

  async function load(preserveDraft = false) {
    loading = true;
    failure = '';
    const previous = selected?.id;
    const previousDraft = draft;
    const previousEdits = { ...metadataEdits };
    try {
      const result = deck
        ? await request<{ conflicts: Conflict[] }>('/api/v1/client/sync', { action: 'conflicts', deck })
        : await request<{ conflicts: Conflict[] }>('/api/v1/sync/conflicts');
      rows = result.conflicts;
      setSelection(rows.find(row => row.id === previous) ?? rows[0]);
      if (preserveDraft && selected?.id === previous) {
        draft = previousDraft;
        metadataEdits = previousEdits;
        editing = true;
      }
    } catch {
      failure = 'sync_conflict.load_error';
    } finally {
      loading = false;
    }
  }

  function applySide(diff: Difference, side: 'local' | 'remote') {
    editing = true;
    const payload = parse(draft);
    const value = diff[side];
    if (diff.field) {
      const pair = value as { html: string; markdown?: string } | undefined;
      const fields = { ...payload.fields as Payload | undefined };
      const markdown = { ...payload.markdown_fields as Payload | undefined };
      if (pair) payload.fields = { ...fields, [diff.key]: pair.html };
      else {
        delete fields[diff.key];
        payload.fields = fields;
      }
      delete markdown[diff.key];
      if (pair?.markdown !== undefined) payload.markdown_fields = { ...markdown, [diff.key]: pair.markdown };
      else if (Object.keys(markdown).length) payload.markdown_fields = markdown;
      else delete payload.markdown_fields;
    } else {
      delete metadataEdits[diff.key];
      if (value === undefined) delete payload[diff.key];
      else Object.defineProperty(payload, diff.key, { value, enumerable: true, configurable: true });
    }
    draft = JSON.stringify(payload);
    failure = '';
  }

  function noteField(payload: Payload, key: string, format: 'fields' | 'markdown_fields') {
    return (payload[format] as Record<string, string> | undefined)?.[key];
  }

  function editField(key: string, value: string) {
    const payload = parse(draft);
    const format = noteField(payload, key, 'markdown_fields') === undefined ? 'fields' : 'markdown_fields';
    payload[format] = { ...payload[format] as Payload | undefined, [key]: value };
    draft = JSON.stringify(payload);
  }

  function mergePayload() {
    const payload = parse(draft);
    for (const [key, value] of Object.entries(metadataEdits)) {
      if (value.trim() === '') delete payload[key];
      else Object.defineProperty(payload, key, { value: JSON.parse(value), enumerable: true, configurable: true });
    }
    return payload;
  }

  async function resolve(choice: Action) {
    if (!selected || stale || action) return;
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
      const decision = {
        action: choice, expected_version: selected.remote_version, payload,
        confirm_card_removal: confirmRemoval || undefined,
      };
      if (deck) {
        await request('/api/v1/client/sync', {
          action: 'resolve_conflict', deck,
          resolution: { ...decision, id: selected.id, expected_local_version: selected.local_version },
        });
      } else {
        await request('/api/v1/sync/conflicts/' + selected.id + '/resolve', decision);
      }
      onresolved();
      await load();
    } catch (error) {
      const code = error instanceof ApiClientError ? error.code : '';
      stale = code === 'version_conflict';
      removalRequired = code === 'card_removal_unconfirmed';
      if (stale) failure = 'sync_conflict.stale';
      else if (removalRequired) failure = 'sync_conflict.card_removal';
      else if (code === 'note_type_in_use' || code === 'note_type_purge_unconfirmed') failure = 'sync_conflict.type_references';
      else if (error instanceof ApiClientError && error.status === 400) failure = 'sync_conflict.invalid_choice';
      else failure = 'sync_conflict.resolve_error';
    } finally {
      action = undefined;
    }
  }

  function typeLabel(entity: string) {
    return entity === 'note_type' ? 'sync_conflict.note_type' : 'sync_conflict.note';
  }

  function display(value: unknown) {
    if (typeof value === 'string') return value;
    if (value === undefined) return $t('sync_conflict.absent');
    return JSON.stringify(value, null, 2);
  }

  function label(diff: Difference) {
    if (diff.field) return selected?.field_names?.[diff.key] ?? diff.key;
    const labels: Record<string, string> = {
      note_type_id: 'sync_conflict.note_type', name: 'sync_conflict.name', config: 'sync_conflict.config',
      tags: 'sync_conflict.tags', source_url: 'sync_conflict.source_url', extra: 'sync_conflict.extra', deleted: 'sync_conflict.deleted',
    };
    const key = labels[diff.key];
    return key ? $t(key) : diff.key;
  }

  onMount(() => { void load(); });
</script>

<Dialog open title={$t('sync_conflict.title')} class="max-w-6xl" testId="sync-conflict-dialog"
  onOpenChange={open => { if (!open) onclose(); }}>
  {#if failure}
    <p role="alert" class="mb-3 text-sm text-destructive">{$t(failure)}</p>
    {#if stale || failure === 'sync_conflict.load_error'}
      <Button size="sm" variant="outline" loading={loading} onclick={() => load(editing)}>{$t('decks.retry')}</Button>
    {/if}
  {/if}
  {#if loading}
    <p role="status" class="py-4 text-sm text-muted-foreground">{$t('sync_conflict.loading')}</p>
  {:else if !rows.length && !failure}
    <p class="py-4 text-sm text-muted-foreground">{$t('sync_conflict.empty')}</p>
  {:else if selected}
    <label class="block text-sm font-medium">
      {$t('sync_conflict.record')}
      <select class="mt-1 block w-full rounded-md border border-border bg-background p-2" data-testid="sync-conflict-record"
        value={String(selected.id)} disabled={!!action}
        onchange={event => setSelection(rows.find(row => String(row.id) === event.currentTarget.value))}>
        {#each rows as row (row.id)}
          <option value={String(row.id)}>{$t(typeLabel(row.entity))} · {row.entity_id}</option>
        {/each}
      </select>
    </label>
    <div class="mt-4 overflow-x-auto rounded-lg border border-border">
      <div class="min-w-[36rem]">
        <div class="grid grid-cols-3 divide-x divide-border border-b border-border bg-muted/60 text-sm font-semibold">
          <div class="px-3 py-2">{$t('sync_conflict.local')}</div>
          <div class="bg-background px-3 py-2">{$t('sync_conflict.merge_result')}</div>
          <div class="px-3 py-2">{$t('sync_conflict.remote')}</div>
        </div>
        {#each differences as diff (String(diff.field) + diff.key)}
          {@const fieldFormat = noteField(merged, diff.key, 'markdown_fields') === undefined ? 'fields' : 'markdown_fields'}
          <section class="border-b border-border last:border-b-0">
            <h3 class="break-all border-b border-border bg-muted/40 px-3 py-1 text-xs font-medium">{label(diff)}</h3>
            <div class="grid grid-cols-3 divide-x divide-border">
              <div class="relative min-w-0 bg-selected/35 p-3 pr-11" data-testid="sync-conflict-local">
                <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-words text-xs">{display(diff.local)}</pre>
                {#if diff.key !== 'deleted'}
                  <Button size="icon" variant="ghost" class="absolute right-2 top-2 size-7"
                    label={$t('sync_conflict.copy_local', { field: label(diff) })} disabled={stale || !!action}
                    onclick={() => applySide(diff, 'local')}><ArrowRight class="size-4" aria-hidden="true" /></Button>
                {/if}
              </div>
              <div class="min-w-0 bg-background p-3">
                {#if diff.key === 'deleted'}
                  <p class="text-xs text-muted-foreground">{$t('sync_conflict.delete_choice')}</p>
                {:else if diff.field}
                  <label class="block">
                    <span class="mb-1 block text-xs text-muted-foreground">{fieldFormat === 'markdown_fields' ? 'Markdown' : 'HTML'}</span>
                    <textarea class="min-h-20 w-full rounded-md border border-border bg-background p-2 font-mono text-xs"
                      aria-label={$t('sync_conflict.edit_field', { field: label(diff) })} data-testid="sync-conflict-merge"
                      value={noteField(merged, diff.key, fieldFormat) ?? ''} placeholder={$t('sync_conflict.absent')} spellcheck="false"
                      disabled={stale || !!action} oninput={event => { editing = true; editField(diff.key, event.currentTarget.value); }}></textarea>
                  </label>
                {:else}
                  <textarea class="min-h-20 w-full rounded-md border border-border bg-background p-2 font-mono text-xs"
                    aria-label={$t('sync_conflict.edit_field', { field: label(diff) })} spellcheck="false" disabled={stale || !!action}
                    value={metadataEdits[diff.key] ?? JSON.stringify(merged[diff.key], null, 2) ?? ''}
                    placeholder={$t('sync_conflict.absent')}
                    oninput={event => { editing = true; metadataEdits[diff.key] = event.currentTarget.value; }}></textarea>
                {/if}
              </div>
              <div class="relative min-w-0 bg-selected/35 p-3 pl-11" data-testid="sync-conflict-remote">
                {#if diff.key !== 'deleted'}
                  <Button size="icon" variant="ghost" class="absolute left-2 top-2 size-7"
                    label={$t('sync_conflict.copy_remote', { field: label(diff) })} disabled={stale || !!action}
                    onclick={() => applySide(diff, 'remote')}><ArrowLeft class="size-4" aria-hidden="true" /></Button>
                {/if}
                <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-words text-xs">{display(diff.remote)}</pre>
              </div>
            </div>
          </section>
        {:else}
          <p class="p-3 text-sm text-muted-foreground">{$t('sync_conflict.equal')}</p>
        {/each}
      </div>
    </div>
    {#if removalRequired}
      <label class="mt-3 flex items-start gap-2 text-sm">
        <input type="checkbox" class="mt-1" bind:checked={confirmRemoval} />
        {$t('sync_conflict.confirm_card_removal')}
      </label>
    {/if}
    <div class="mt-4 flex flex-wrap justify-end gap-2">
      <Button variant="outline" disabled={stale || !!action} loading={action === 'keep_local'}
        onclick={() => resolve('keep_local')}>{$t('sync_conflict.keep_local')}</Button>
      <Button variant="outline" disabled={stale || !!action} loading={action === 'keep_remote'}
        onclick={() => resolve('keep_remote')}>{$t('sync_conflict.keep_remote')}</Button>
      <Button disabled={!editing || stale || !!action} loading={action === 'merge'}
        onclick={() => resolve('merge')}>{$t('sync_conflict.save_merge')}</Button>
    </div>
  {/if}
  <div class="mt-4 flex justify-end">
    <Button variant="ghost" disabled={!!action} onclick={onclose}>{$t('sync_conflict.close')}</Button>
  </div>
</Dialog>
