<script lang="ts">
  import { tick } from 'svelte';
  import { ChevronLeft, ChevronRight, Layers } from '@lucide/svelte';
  import { apiClient, type Note, type NoteListParams, type NoteType } from '../api';
  import { summarizeNoteFields } from '../format';
  import { t } from '../i18n';
  import Button from './ui/Button.svelte';
  import Skeleton from './ui/Skeleton.svelte';

  interface Props {
    deckId: string;
    noteId: string;
    noteTypes: NoteType[];
    initialPage: number;
    query: string;
    tag: string;
    sort: 'created' | 'custom';
    returnHref: string;
    linkFor: (id: string, page: number) => string;
    onfollow: (event: MouseEvent, href: string) => void;
  }

  let { deckId, noteId, noteTypes, initialPage, query, tag, sort, returnHref, linkFor, onfollow }: Props = $props();
  const perPage = 50;
  let deckName = $state('');
  let pageOverride = $state<number | null>(null);
  let retry = $state(0);
  let page = $derived(pageOverride ?? initialPage);
  let notes = $state<Note[]>([]);
  let total = $state(0);
  let loading = $state(true);
  let failed = $state(false);
  let list = $state<HTMLElement>();
  const fieldOrder = $derived(Object.fromEntries(noteTypes.map((type) => [type.id, type.config.fields.map((field) => field.id)])));
  const pageCount = $derived(Math.max(1, Math.ceil(total / perPage)));

  $effect(() => {
    const id = deckId;
    let active = true;
    void apiClient.getDeck(id).then((deck) => {
      if (active) deckName = deck?.name ?? '';
    }).catch(() => {});
    return () => { active = false; };
  });

  $effect(() => {
    const id = deckId;
    const filters: NoteListParams = { page, per_page: perPage, q: query, tag, sort: sort === 'custom' ? 'custom' : undefined };
    void retry;
    let active = true;
    loading = true;
    failed = false;
    void apiClient.getDeckNotes(id, filters).then(async (response) => {
      if (!active) return;
      notes = response.notes;
      total = response.total;
      loading = false;
      await tick();
      if (!active || !list) return;
      const current = list.querySelector<HTMLElement>('[aria-current="page"]');
      list.scrollTop = current ? Math.max(0, current.offsetTop - list.clientHeight / 2) : 0;
    }).catch(() => {
      if (!active) return;
      failed = true;
      loading = false;
    });
    return () => { active = false; };
  });
</script>

<nav
  id="note-deck-sidebar"
  aria-label={$t('note_edit.deck_panel.label')}
  data-testid="note-deck-sidebar"
  class="flex max-h-[45vh] min-w-0 flex-col overflow-hidden rounded-lg border border-border bg-surface mb-5 xl:sticky xl:top-6 xl:col-start-1 xl:row-span-2 xl:row-start-1 xl:mb-0 xl:self-start xl:max-h-[calc(100dvh-3rem)]"
>
  <div class="border-b border-border px-3 py-2.5">
    <a href={returnHref} onclick={(event) => onfollow(event, returnHref)} class="flex min-w-0 items-center gap-2 rounded-sm text-sm font-semibold text-foreground hover:underline">
      <Layers class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span class="truncate">{deckName || $t('notes.deck_title')}</span>
    </a>
    {#if !loading && !failed}
      <p class="mt-1 text-xs text-muted-foreground">{$t('note_edit.deck_panel.count', { count: total })}</p>
    {/if}
  </div>
  <div class="relative min-h-0 flex-1 space-y-0.5 overflow-y-auto p-1.5" bind:this={list} aria-busy={loading}>
    {#if loading}
      <div class="p-2"><Skeleton testId="note-deck-loading" label={$t('common.loading')} lines={4} /></div>
    {:else if failed}
      <div class="space-y-2 p-2">
        <p role="alert" class="text-xs text-muted-foreground">{$t('notes.failed')}</p>
        <Button type="button" variant="outline" size="sm" onclick={() => (retry += 1)}>{$t('common.retry')}</Button>
      </div>
    {:else if !notes.length}
      <p class="p-2 text-xs text-muted-foreground">{$t('notes.empty_filter')}</p>
    {:else}
      {#each notes as note (note.id)}
        {@const summary = summarizeNoteFields(note.fields, fieldOrder[note.note_type ?? ''])}
        {@const title = summary.primary || $t('note_edit.deck_panel.untitled')}
        {@const href = linkFor(note.id, page)}
        <a
          {href}
          title={title}
          aria-current={note.id === noteId ? 'page' : undefined}
          data-testid="note-deck-card-{note.id}"
          onclick={(event) => {
            if (note.id === noteId) event.preventDefault();
            else onfollow(event, href);
          }}
          class="block truncate rounded-md px-2.5 py-2 text-sm text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring aria-[current=page]:bg-brand-soft aria-[current=page]:font-semibold aria-[current=page]:text-brand"
        >{title}</a>
      {/each}
    {/if}
  </div>
  {#if pageCount > 1 || page > 1}
    <div class="flex items-center justify-between gap-1 border-t border-border p-1.5 text-xs tabular-nums text-muted-foreground">
      <Button type="button" variant="ghost" size="icon" class="size-7" label={$t('notes.prev_page')} disabled={loading || page <= 1} onclick={() => (pageOverride = page - 1)}>
        <ChevronLeft class="size-4" aria-hidden="true" />
      </Button>
      <span aria-live="polite">{page} / {pageCount}</span>
      <Button type="button" variant="ghost" size="icon" class="size-7" label={$t('notes.next_page')} disabled={loading || page >= pageCount} onclick={() => (pageOverride = page + 1)}>
        <ChevronRight class="size-4" aria-hidden="true" />
      </Button>
    </div>
  {/if}
</nav>
