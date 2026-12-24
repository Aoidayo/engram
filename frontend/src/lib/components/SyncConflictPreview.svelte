<script lang="ts">
  import { apiClient } from '../api';
  import type { NotePreviewCard, NoteTypeConfig } from '../api/types';
  import { t } from '../i18n';
  import CardFrame from './CardFrame.svelte';

  type Target = { id: string; fields: Record<string, string> };

  let { deckID, entity, payload, targets, replica, face, title }: {
    deckID?: string; entity: string; payload?: Record<string, unknown>;
    targets?: Record<string, Target>; replica: boolean; face: 'front' | 'back'; title: string;
  } = $props();

  let cards = $state<NotePreviewCard[]>([]);
  let cardIndex = $state(0);
  let status = $state('loading');
  let attempt = $state(0);
  const card = $derived(cards[cardIndex]);
  const request = $derived.by(() => {
    if (!payload || payload.deleted || !deckID) return undefined;
    if (entity === 'note_type') {
      const config = payload.config as NoteTypeConfig | undefined;
      if (!Array.isArray(config?.fields) || !Array.isArray(config.templates) ||
        !config.fields.every(field => typeof field?.id === 'string' && typeof field.name === 'string')) return undefined;
      const fields = Object.fromEntries(config.fields.map(field =>
        [field.id, config.kind === 'cloze' ? '{{c1::' + field.name + '}}' : field.name]));
      return { config, fields, tags: [] };
    }
    const type = payload.note_type_id;
    if (typeof type !== 'string') return undefined;
    const target = targets && Object.hasOwn(targets, type) ? targets[type] : undefined;
    if (replica && !target) return undefined;
    const fields = Object.entries(payload.fields ?? {});
    if (target && fields.some(([id]) => !Object.hasOwn(target.fields, id))) return undefined;
    const markdown = payload.markdown_fields as Record<string, string> | undefined;
    return {
      noteTypeID: target?.id ?? type,
      fields: Object.fromEntries(fields.map(([id, html]) =>
        [target?.fields[id] ?? id, typeof markdown?.[id] === 'string' ? { markdown: markdown[id] } : html])),
      tags: (Array.isArray(payload.tags) ? payload.tags : []) as string[],
    };
  });

  $effect(() => {
    const body = request;
    const id = deckID;
    void attempt;
    cards = [];
    if (!body || !id) return;
    status = 'loading';
    const controller = new AbortController();
    const options = { frame: true, tags: body.tags, signal: controller.signal };
    const timer = setTimeout(async () => {
      try {
        const result = body.config
          ? await apiClient.previewNoteDraft(id, body.config, body.fields as Record<string, string>, body.tags, options)
          : await apiClient.previewNote(id, body.noteTypeID!, body.fields, options);
        if (controller.signal.aborted) return;
        cards = result.cards;
        cardIndex = Math.min(cardIndex, Math.max(0, cards.length - 1));
        status = 'ready';
      } catch {
        if (!controller.signal.aborted) status = 'error';
      }
    }, 160);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  });
</script>

{#if payload?.deleted}
  <p class="rounded-md bg-destructive-soft p-3 text-sm text-destructive-foreground">{$t('sync_conflict.deleted_side')}</p>
{:else if !request}
  <p class="p-2 text-sm text-muted-foreground">{$t(payload ? 'sync_conflict.preview_unavailable' : 'sync_conflict.invalid_merge')}</p>
{:else if status === 'loading'}
  <p class="p-2 text-sm text-muted-foreground" role="status">{$t('sync_conflict.preview_loading')}</p>
{:else if status === 'error'}
  <p class="p-2 text-sm text-muted-foreground" role="status">{$t('sync_conflict.preview_error')}</p>
  <button type="button" class="m-2 rounded-md border border-border bg-background px-2 py-1 text-xs hover:bg-muted"
    onclick={() => { attempt++; }}>{$t('decks.retry')}</button>
{:else if card}
  {#if cards.length > 1}
    <select aria-label={title + ' · ' + $t('sync_conflict.preview_card')} bind:value={cardIndex}
      class="mb-2 w-full rounded-md border border-input bg-background px-2 py-1 text-sm">
      {#each cards as item, index}
        <option value={index}>{item.template}{item.cloze_ordinal > 0 ? ' · ' + item.cloze_ordinal : ''}</option>
      {/each}
    </select>
  {/if}
  {@const data = card[face]}
  <div class="overflow-hidden rounded-md border border-border bg-background">
    <CardFrame html={data.html} css={data.css} bodyClass={data.body_class} mediaBase={data.media_base}
      side={face === 'front' ? 'question' : 'answer'} avTags={data.av_tags} focusAnswer={false}
      title={title} />
  </div>
{:else}
  <p class="p-2 text-sm text-muted-foreground">{$t('sync_conflict.preview_unavailable')}</p>
{/if}
