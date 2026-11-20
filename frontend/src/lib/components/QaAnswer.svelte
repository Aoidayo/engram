<script lang="ts">
  import { LoaderCircle } from '@lucide/svelte';
  import CardFrame, { type CardFrameKey } from './CardFrame.svelte';
  import Button from './ui/Button.svelte';
  import { NOTE_PREVIEW_CSS, faceStyle } from '../card-frame';
  import type { CardImage } from '../card-image';
  import type { QaItem } from '../deck-qa';
  import { t } from '../i18n';

  let { item, opened, onanswerready, onimage, onkey }: {
    item: QaItem;
    opened: boolean;
    onanswerready: (id: string) => void;
    onimage: (image: CardImage) => void;
    onkey: (message: CardFrameKey, frame: HTMLIFrameElement) => void;
  } = $props();

  let originalOpen = $state(false);
  let questionReady = $state(false);
  let answerReady = $state(false);
  let delayed = $state(false);
  let questionAttempt = $state(0);
  let answerAttempt = $state(0);
  const waiting = $derived(opened && ((originalOpen && !questionReady) || !answerReady));

  $effect(() => {
    if (!opened) originalOpen = false;
    if (!opened || !originalOpen) questionReady = false;
  });

  $effect(() => {
    void [questionAttempt, answerAttempt];
    delayed = false;
    if (!waiting) return;
    const timer = setTimeout(() => (delayed = true), 10_000);
    return () => clearTimeout(timer);
  });

  function retryPending(): void {
    if (originalOpen && !questionReady) questionAttempt++;
    if (!answerReady) answerAttempt++;
  }
</script>

<div class="min-h-10 space-y-2 border-s-2 border-muted ps-4 pb-2 sm:ps-5">
  {#if waiting}
    <div class="flex flex-wrap items-center gap-2 py-1 text-xs text-muted-foreground" role="status" data-testid="qa-face-loading">
      {#if delayed}
        <span>{$t('deck.qa.render_delayed')}</span>
        <Button variant="outline" size="xs" onclick={retryPending}>{$t('common.retry')}</Button>
      {:else}
        <LoaderCircle class="size-3.5 motion-safe:animate-spin" aria-hidden="true" />
        <span>{$t('deck.qa.rendering_item')}</span>
      {/if}
    </div>
  {/if}
  {#if opened}
    <details open={originalOpen} ontoggle={(event) => (originalOpen = event.currentTarget.open)}>
      <summary class="w-fit cursor-pointer rounded-sm text-xs font-medium text-muted-foreground hover:text-foreground">{$t('deck.qa.original_question')}</summary>
      {#if originalOpen}
        {#key questionAttempt}
          <CardFrame
            html={item.card.front.html}
            css={faceStyle(NOTE_PREVIEW_CSS, item.card.front.css)}
            bodyClass={item.card.front.body_class}
            mediaBase={item.card.front.media_base}
            avTags={item.card.front.av_tags ?? []}
            ordinal={item.card.ordinal}
            bind:shown={questionReady}
            side="question"
            focusAnswer={false}
            title={$t('deck.qa.original_question')}
            {onimage}
            {onkey}
          />
        {/key}
      {/if}
    </details>
    <p class="border-t border-border pt-2 text-xs font-medium text-muted-foreground">{$t('deck.qa.answer')}</p>
  {/if}
  {#key answerAttempt}
    <CardFrame
      html={item.card.back.html}
      css={faceStyle(NOTE_PREVIEW_CSS, item.card.back.css)}
      bodyClass={item.card.back.body_class}
      mediaBase={item.card.back.media_base}
      avTags={item.card.back.av_tags ?? []}
      ordinal={item.card.ordinal}
      answerOnly={item.card.answer_includes_question}
      playbackPaused={!opened}
      bind:shown={answerReady}
      onshown={() => onanswerready(item.card.card_id)}
      side="answer"
      focusAnswer={false}
      title={$t('deck.qa.answer')}
      {onimage}
      {onkey}
    />
  {/key}
</div>
