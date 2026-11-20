<script lang="ts">
  import { getContext, tick } from 'svelte';
  import { get } from 'svelte/store';
  import { SvelteSet } from 'svelte/reactivity';
  import { BookOpen, ChevronDown, ChevronLeft, ChevronRight, Maximize2, Minimize2, PanelRightClose, PanelRightOpen } from '@lucide/svelte';
  import { apiClient, type DeckPreviewCard } from '../api';
  import { authStore } from '../auth';
  import type { CardImage } from '../card-image';
  import type { CardFrameKey } from '../components/CardFrame.svelte';
  import { READING_FOCUS, type SetReadingFocus } from '../components/shell/reading-focus';
  import QaAnswer from '../components/QaAnswer.svelte';
  import RoamImagePreview from '../components/RoamImagePreview.svelte';
  import Button from '../components/ui/Button.svelte';
  import EmptyState from '../components/ui/EmptyState.svelte';
  import Page from '../components/ui/Page.svelte';
  import PageHeader from '../components/ui/PageHeader.svelte';
  import Skeleton from '../components/ui/Skeleton.svelte';
  import { qaSections } from '../deck-qa';
  import { t } from '../i18n';
  import { routeStore } from '../router';
  import { readTagOrder, tagOrderStorageKey } from '../tag-order';

  const perPage = 40;
  const deckId = $derived($routeStore.params.id || '');
  const deckPath = $derived(`/decks/${encodeURIComponent(deckId)}`);
  const storageKey = $derived(tagOrderStorageKey($authStore.user?.id, deckId));
  const setShellFocus = getContext<SetReadingFocus | undefined>(READING_FOCUS);
  function focusPreferenceKey(id: string) {
    return `engram:qa-focus:v1:${encodeURIComponent(id)}`;
  }

  function initialFocusMode() {
    try {
      const id = get(routeStore).params.id;
      return !!id && window.sessionStorage.getItem(focusPreferenceKey(id)) === '1';
    } catch {
      return false;
    }
  }

  let focusMode = $state(initialFocusMode());
  $effect(() => {
    setShellFocus?.('deck-qa', focusMode);
    return () => setShellFocus?.('deck-qa', false);
  });
  let title = $state('');
  let cards = $state<DeckPreviewCard[]>([]);
  const readyAnswers = new SvelteSet<string>();
  let savedOrder = $state<string[]>([]);
  let defaultOrder = $state<string[]>([]);
  let loading = $state(true);
  let failed = $state(false);
  let revision = $state(0);
  let expandedAll = $state(false);
  let overrides = $state<Record<string, boolean>>({});
  let imagePreview = $state<CardImage | null>(null);
  let article = $state<HTMLElement>();
  let tocList = $state<HTMLElement>();
  let wide = $state(false);
  let desktopTocVisible = $state(false);
  let mobileTocVisible = $state(false);
  const tocVisible = $derived(wide ? desktopTocVisible : mobileTocVisible);
  let activeSection = $state('');
  let bottomSpace = $state(0);
  let anchor: { id: string; scrollY: number } | null = null;
  const sections = $derived(qaSections(cards, [...new Set([...savedOrder, ...defaultOrder])]));
  const activeIndex = $derived(sections.findIndex(({ id }) => id === activeSection));
  const everyAnswerOpen = $derived(cards.length > 0 && cards.every(({ card_id }) => overrides[card_id] ?? expandedAll));

  function onStorage(event: StorageEvent) {
    if (event.key === storageKey || event.key === null) savedOrder = readTagOrder(storageKey);
  }

  $effect(() => {
    const desktop = window.matchMedia('(min-width: 64rem)');
    const update = () => { wide = desktop.matches; };
    update();
    desktop.addEventListener('change', update);
    return () => desktop.removeEventListener('change', update);
  });

  $effect(() => {
    savedOrder = readTagOrder(storageKey);
  });

  $effect(() => {
    const id = deckId;
    void revision;
    if (!id) return;
    const request = new AbortController();
    title = '';
    cards = [];
    defaultOrder = [];
    readyAnswers.clear();
    activeSection = '';
    bottomSpace = 0;
    anchor = null;
    overrides = {};
    expandedAll = false;
    loading = true;
    failed = false;
    void apiClient.getDeck(id).then((deck) => {
      if (!request.signal.aborted) title = deck?.name ?? '';
    }).catch(() => { /* The heading is supplementary to the deck contents. */ });
    void loadCards(id, request.signal);
    return () => request.abort();
  });

  async function loadCards(id: string, signal: AbortSignal) {
    const collected = new Map<string, DeckPreviewCard>();
    const tagOrder = apiClient.getDeckTags(id, signal).then(({ tags }) => tags.map(({ tag }) => tag)).catch(() => []);
    try {
      for (let page = 1; ; page++) {
        const data = await apiClient.deckPreviewCards(id, { page, perPage, sort: 'custom' }, { frame: true, signal });
        if (signal.aborted) return;
        for (const card of data.cards) collected.set(card.card_id, card);
        if (data.cards.length === 0 || page * data.per_page >= data.total) break;
      }
      const order = await tagOrder;
      if (signal.aborted) return;
      defaultOrder = order;
      cards = [...collected.values()];
    } catch {
      if (!signal.aborted) failed = true;
    } finally {
      if (!signal.aborted) {
        loading = false;
        await tick();
        if (!failed && !signal.aborted) jumpToHash();
      }
    }
  }

  function jumpToHash() {
    if (!location.hash) {
      anchor = null;
      return;
    }
    let id: string;
    try { id = decodeURIComponent(location.hash.slice(1)); } catch { return; }
    const target = document.getElementById(id);
    if (!target?.hasAttribute('data-qa-section')) return;
    target.scrollIntoView({ block: 'start' });
    // When a short article cannot scroll far enough to align a heading, retain the clicked
    // chapter until the reader actually scrolls somewhere else.
    anchor = { id, scrollY: window.scrollY };
    activeSection = id;
  }

  function trackSections(node: HTMLElement, headings: Array<{ id: string; heading: HTMLElement }>) {
    let frame = 0;
    // Section headings are in document order. Find the first one that has not passed
    // behind the top bar, rather than advancing through headings below it.
    function update() {
      frame = 0;
      const first = headings[0];
      if (!first) return;
      if (anchor && Math.abs(anchor.scrollY - window.scrollY) < 1 && headings.some(({ id }) => id === anchor?.id)) return;
      anchor = null;
      const viewportTop = Number.parseFloat(getComputedStyle(first.heading).scrollMarginTop) || 0;
      const viewportBottom = document.documentElement.clientHeight;
      let low = 0;
      let high = headings.length;
      while (low < high) {
        const mid = (low + high) >>> 1;
        if (headings[mid]!.heading.getBoundingClientRect().bottom <= viewportTop) low = mid + 1;
        else high = mid;
      }
      const candidate = headings[low];
      // When only body content is visible, stay on the section whose heading just passed.
      activeSection = candidate && candidate.heading.getBoundingClientRect().top < viewportBottom
        ? candidate.id
        : headings[Math.max(0, low - 1)]!.id;
    }
    function schedule() {
      if (!frame) frame = window.requestAnimationFrame(update);
    }
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule);
    observer?.observe(node);
    window.addEventListener('scroll', schedule, { passive: true });
    window.addEventListener('resize', schedule, { passive: true });
    schedule();
    return () => {
      observer?.disconnect();
      window.removeEventListener('scroll', schedule);
      window.removeEventListener('resize', schedule);
      if (frame) window.cancelAnimationFrame(frame);
    };
  }

  $effect(() => {
    const node = article;
    const ids = sections.map((section) => section.id);
    void focusMode;
    if (!node || !ids.length) return;
    let cleanup: (() => void) | undefined;
    let current = true;
    void tick().then(() => {
      if (!current) return;
      const headings = Array.from(node.querySelectorAll<HTMLElement>('[data-qa-section]')).flatMap((section) =>
        section.firstElementChild instanceof HTMLElement ? [{ id: section.id, heading: section.firstElementChild }] : []);
      cleanup = trackSections(node, headings);
    });
    return () => {
      current = false;
      cleanup?.();
    };
  });

  $effect(() => {
    const toc = tocList;
    const id = activeSection;
    if (!toc || !id || !tocVisible) return;
    void tick().then(() => {
      if (toc !== tocList || id !== activeSection || toc.clientHeight === 0) return;
      const link = toc.querySelector<HTMLElement>('[aria-current="location"]');
      if (!link) return;
      const bounds = toc.getBoundingClientRect();
      const item = link.getBoundingClientRect();
      if (item.top < bounds.top) toc.scrollTop += item.top - bounds.top - 8;
      else if (item.bottom > bounds.bottom) toc.scrollTop += item.bottom - bounds.bottom + 8;
    });
  });

  function releaseBottomSpace() {
    const surface = document.scrollingElement;
    if (bottomSpace && surface && window.scrollY + surface.clientHeight <= surface.scrollHeight - bottomSpace) {
      bottomSpace = 0;
    }
  }

  async function toggleQuestion(event: MouseEvent, id: string, opened: boolean) {
    const button = event.currentTarget as HTMLButtonElement;
    const before = button.getBoundingClientRect().top;
    const surface = document.scrollingElement;
    if (surface && opened && window.scrollY > 0) {
      const answer = document.getElementById(`qa-answer-${id}`);
      const removedHeight = answer?.getBoundingClientRect().height ?? 0;
      // Near the end, a collapse can make the current scroll position unreachable.
      // Temporarily keep just enough room below the article to leave the question in place.
      const naturalHeight = surface.scrollHeight - bottomSpace - removedHeight;
      bottomSpace = Math.max(bottomSpace, Math.ceil(window.scrollY + surface.clientHeight - naturalHeight));
    }
    overrides[id] = !opened;
    await tick();
    if (!button.isConnected) return;
    const shift = button.getBoundingClientRect().top - before;
    if (Math.abs(shift) >= 1) window.scrollBy({ top: shift, behavior: 'instant' });
    if (surface && bottomSpace) {
      const needed = window.scrollY + surface.clientHeight - (surface.scrollHeight - bottomSpace);
      bottomSpace = Math.max(0, Math.min(bottomSpace, Math.ceil(needed)));
    }
  }

  function toggleAll() {
    bottomSpace = 0;
    expandedAll = !everyAnswerOpen;
    overrides = {};
  }

  async function setFocusMode(enabled: boolean) {
    if (focusMode === enabled) return;
    const contents = article;
    const scrolled = window.scrollY > 1;
    const before = contents?.getBoundingClientRect().top ?? 0;
    focusMode = enabled;
    try {
      const key = focusPreferenceKey(deckId);
      if (deckId && enabled) window.sessionStorage.setItem(key, '1');
      else if (deckId) window.sessionStorage.removeItem(key);
    } catch {
      // A browser that blocks storage can still use the mode until the page reloads.
    }
    await tick();
    if (!contents?.isConnected || !scrolled || focusMode !== enabled) return;
    // Keep the same line of the same answer in view when the mobile shell bar is added or removed.
    // The article also retains its original max width, so changing mode does not reflow its frames.
    const shift = contents.getBoundingClientRect().top - before;
    if (Math.abs(shift) >= 1) window.scrollBy({ top: shift, behavior: 'instant' });
  }

  function onWindowKey(event: KeyboardEvent) {
    if (!focusMode || imagePreview || event.key !== 'Escape' || event.defaultPrevented || event.isComposing
      || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    if (!event.repeat) void setFocusMode(false);
  }

  function onFrameKey(message: CardFrameKey, frame: HTMLIFrameElement) {
    if (!focusMode || imagePreview || document.activeElement !== frame || !article?.contains(frame)
      || message.key !== 'Escape' || message.alt || message.ctrl || message.meta || message.shift) return;
    void setFocusMode(false);
  }

  function toggleToc() {
    if (wide) desktopTocVisible = !desktopTocVisible;
    else mobileTocVisible = !mobileTocVisible;
  }

  async function sectionLink(event: MouseEvent) {
    if (wide || !mobileTocVisible || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    // Close the in-flow panel before resolving the heading's final offset.
    mobileTocVisible = false;
    await tick();
    jumpToHash();
  }
</script>

<svelte:window onstorage={onStorage} onhashchange={jumpToHash} onscroll={releaseBottomSpace} onkeydown={onWindowKey} />

{#snippet tocPanel(overlay: boolean)}
  <aside id="qa-toc-panel" hidden={!tocVisible || !sections.length} aria-labelledby="qa-toc-heading"
    class="overflow-hidden rounded-xl border border-border bg-popover text-foreground {overlay
      ? 'absolute inset-x-0 top-full z-30 mt-2 shadow-lg'
      : 'shadow-sm lg:sticky lg:top-[calc(var(--app-header-h,0px)+var(--qa-sticky-h,0px)+1.25rem)] lg:col-start-2 lg:row-start-1'}">
    <div class="flex min-h-12 items-center gap-2.5 border-b border-border bg-muted/35 px-3.5 py-2.5">
      <p id="qa-toc-heading" class="min-w-0 flex-1 text-sm font-semibold">{$t('deck.qa.toc')}</p>
      <span class="shrink-0 rounded-full border border-border bg-background px-2 py-0.5 text-xs tabular-nums text-muted-foreground">
        {#if activeIndex >= 0}{activeIndex + 1} / {/if}{sections.length}
      </span>
    </div>
    <nav bind:this={tocList} aria-labelledby="qa-toc-heading"
      class="max-h-[45dvh] space-y-0.5 overflow-y-auto overscroll-contain p-2.5 lg:max-h-[calc(65dvh-3rem)]"
      data-testid="qa-toc">
      {#each sections as section (section.id)}
        <a
          href={`#${encodeURIComponent(section.id)}`}
          aria-current={activeSection === section.id ? 'location' : undefined}
          class="relative flex items-start gap-2 rounded-md pe-2 py-1.5 text-sm leading-5 wrap-anywhere text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring before:pointer-events-none before:absolute before:inset-y-1.5 before:start-0 before:w-[3px] before:rounded-full before:bg-foreground before:opacity-0 aria-[current=location]:before:opacity-100"
          class:font-medium={section.depth === 0}
          style:padding-inline-start={`${0.75 + Math.min(section.depth, 8) * 0.65}rem`}
          onclick={sectionLink}
        >
          <span aria-hidden="true"
            class="mt-2 size-1.5 shrink-0 rounded-full border border-current text-muted-foreground/65"
            class:bg-current={section.depth === 0}></span>
          <span class="min-w-0">{section.label || $t('deck.qa.untagged')}</span>
        </a>
      {/each}
    </nav>
  </aside>
{/snippet}

<Page testId="deck-qa" class={focusMode ? '[--qa-sticky-h:3rem] md:max-w-[min(72rem,calc(100%_-_var(--app-sidebar-normal-w,0px)))]' : ''}>
  <PageHeader
    title={title || $t('deck.qa.open')}
    description={$t('deck.qa.description')}
    back={focusMode ? undefined : { href: deckPath, label: $t('deck.preview.back') }}
    testId="deck-qa-title"
  />

  {#if focusMode || (!loading && !failed && cards.length)}
    <div class="mb-4 flex h-12 items-center gap-1.5 rounded-lg border border-border bg-background px-2 sm:gap-2 sm:px-3 {focusMode ? 'sticky top-[var(--app-header-h,0px)] z-30 shadow-sm' : ''}"
      data-testid="qa-reader-toolbar">
      {#if focusMode}
        <Button variant="ghost" size="sm" href={deckPath} testId="qa-focus-back" title={$t('deck.preview.back')}>
          <ChevronLeft class="size-4" aria-hidden="true" />
          {$t('deck.qa.back')}
        </Button>
      {/if}
      <span class="min-w-0 flex-1" aria-hidden="true"></span>
      <Button variant="outline" size="sm" onclick={toggleToc} testId="qa-toc-toggle" ariaExpanded={tocVisible} ariaControls="qa-toc-panel"
        disabled={!sections.length}
        label={tocVisible ? $t('deck.qa.hide_toc') : $t('deck.qa.show_toc')}>
        {#if tocVisible}<PanelRightClose class="size-4" aria-hidden="true" />
        {:else}<PanelRightOpen class="size-4" aria-hidden="true" />{/if}
        <span>{$t('deck.qa.toc')}</span>
      </Button>
      {#if !focusMode}
        <Button variant="outline" size="sm" onclick={toggleAll} testId="qa-toggle-all">
          {everyAnswerOpen ? $t('deck.qa.collapse_all') : $t('deck.qa.expand_all')}
        </Button>
      {/if}
      <Button variant="outline" size="sm" onclick={() => void setFocusMode(!focusMode)} testId="qa-focus-toggle"
        label={focusMode ? $t('roam.focus.exit') : $t('roam.focus.enter')} title={focusMode ? $t('roam.focus.exit') : $t('roam.focus.enter')}>
        {#if focusMode}<Minimize2 class="size-4" aria-hidden="true" />
        {:else}<Maximize2 class="size-4" aria-hidden="true" />{/if}
        <span class={focusMode ? '' : 'hidden sm:inline'}>{focusMode ? $t('roam.focus.exit') : $t('roam.focus.enter')}</span>
      </Button>
      {#if focusMode && !wide}
        {@render tocPanel(true)}
      {/if}
    </div>
  {/if}

  {#if loading}
    <p class="mb-2 text-xs text-muted-foreground">{$t('deck.qa.loading_cards')}</p>
    <Skeleton testId="qa-loading" label={$t('deck.qa.loading_cards')} variant="lines" lines={6} />
  {:else if failed}
    <div class="rounded-lg border border-border p-6 text-center" role="alert">
      <p class="mb-3 text-sm text-muted-foreground">{$t('deck.preview.failed')}</p>
      <Button variant="outline" onclick={() => revision++}>{$t('common.retry')}</Button>
    </div>
  {:else if sections.length === 0}
    <EmptyState icon={BookOpen} text={$t('deck.preview.empty')} />
  {:else}
    <p class="mb-3 text-xs tabular-nums text-muted-foreground" data-testid="qa-render-progress">
      {$t(readyAnswers.size === cards.length ? 'deck.qa.render_complete' : 'deck.qa.render_progress', { current: readyAnswers.size, total: cards.length })}
    </p>
    <div class="grid items-start gap-6 {tocVisible ? 'lg:grid-cols-[minmax(0,1fr)_14rem] xl:grid-cols-[minmax(0,1fr)_16rem]' : ''}">
      {#if !focusMode || wide}
        {@render tocPanel(false)}
      {/if}
      <article bind:this={article} class="min-w-0 rounded-xl border border-border bg-card px-4 py-5 text-card-foreground sm:px-7 lg:col-start-1 lg:row-start-1 [overflow-anchor:none]">
        {#each sections as section (section.id)}
          {@const level = Math.min(section.depth + 2, 6)}
          <section id={section.id} data-qa-section class="scroll-mt-[calc(var(--app-header-h,0px)+var(--qa-sticky-h,0px)+1rem)] first:mt-0 {section.depth === 0 ? 'mt-8' : 'mt-5'}">
            <svelte:element this={`h${level}`} class="mb-2 scroll-mt-[calc(var(--app-header-h,0px)+var(--qa-sticky-h,0px))] border-s-2 border-primary ps-3 font-semibold tracking-tight wrap-anywhere {section.depth === 0 ? 'text-2xl' : 'text-lg'}">
              {section.label || $t('deck.qa.untagged')}
            </svelte:element>
            {#each section.cards as item (item.card.card_id)}
              {@const id = item.card.card_id}
              {@const opened = overrides[id] ?? expandedAll}
              <div class="relative my-1" data-testid="qa-item">
                <svelte:element this={`h${Math.min(level + 1, 6)}`}>
                  <button
                    type="button"
                    class="flex w-full items-start gap-2 rounded-md p-2 text-start leading-6 font-medium hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring"
                    aria-expanded={opened}
                    aria-controls={`qa-answer-${id}`}
                    onclick={(event) => void toggleQuestion(event, id, opened)}
                  >
                    <span class="grid h-6 w-4 shrink-0 place-items-center text-muted-foreground" aria-hidden="true">
                      {#if opened}<ChevronDown class="size-4" />
                      {:else}<ChevronRight class="size-4" />{/if}
                    </span>
                    <span class="shrink-0 text-muted-foreground" aria-hidden="true">Q:</span>
                    <span class="min-w-0 wrap-anywhere">{item.question || $t('deck.qa.non_text_question')}</span>
                  </button>
                </svelte:element>
                <!-- The collapsed face keeps its full layout width so its sandbox can render and measure before opening. -->
                <div id={`qa-answer-${id}`} class="ms-6 {!opened ? 'invisible absolute inset-x-0 top-full h-0 overflow-hidden' : ''}"
                  inert={!opened} aria-hidden={!opened}>
                  <QaAnswer {item} {opened} onanswerready={(id) => readyAnswers.add(id)} onkey={onFrameKey} onimage={(image) => (imagePreview = image)} />
                </div>
              </div>
            {/each}
          </section>
        {/each}
      </article>
    </div>
  {/if}
  {#if bottomSpace > 0}<div aria-hidden="true" style:height={`${bottomSpace}px`}></div>{/if}
</Page>
{#if imagePreview}
  <RoamImagePreview image={imagePreview} onClose={() => (imagePreview = null)} />
{/if}
