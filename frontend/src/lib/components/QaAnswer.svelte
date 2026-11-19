<script lang="ts">
  import CardFrame, { type CardFrameKey } from './CardFrame.svelte';
  import { NOTE_PREVIEW_CSS, faceStyle } from '../card-frame';
  import type { CardImage } from '../card-image';
  import type { QaItem } from '../deck-qa';
  import { t } from '../i18n';

  let { item, opened, onimage, onkey }: {
    item: QaItem;
    opened: boolean;
    onimage: (image: CardImage) => void;
    onkey: (message: CardFrameKey, frame: HTMLIFrameElement) => void;
  } = $props();
  let originalOpen = $state(false);
</script>

<div class="min-h-10 border-s-2 border-muted ps-4 pb-2 sm:ps-5">
  {#if item.richQuestion}
    <details class="mb-2" ontoggle={(event) => (originalOpen = event.currentTarget.open)}>
      <summary class="w-fit cursor-pointer text-xs text-muted-foreground hover:text-foreground">{$t('deck.qa.original_question')}</summary>
      <CardFrame
        html={item.card.front.html}
        css={faceStyle(NOTE_PREVIEW_CSS, item.card.front.css)}
        bodyClass={item.card.front.body_class}
        mediaBase={item.card.front.media_base}
        avTags={item.card.front.av_tags ?? []}
        ordinal={item.card.ordinal}
        playbackPaused={!opened || !originalOpen}
        side="question"
        focusAnswer={false}
        title={$t('deck.qa.original_question')}
        {onimage}
        {onkey}
      />
    </details>
  {/if}
  <CardFrame
    html={item.card.back.html}
    css={faceStyle(NOTE_PREVIEW_CSS, item.card.back.css)}
    bodyClass={item.card.back.body_class}
    mediaBase={item.card.back.media_base}
    avTags={item.card.back.av_tags ?? []}
    ordinal={item.card.ordinal}
    answerOnly={item.card.answer_includes_question}
    playbackPaused={!opened}
    side="answer"
    focusAnswer={false}
    title={$t('deck.qa.answer')}
    {onimage}
    {onkey}
  />
</div>
