<script lang="ts">
  import { getContext, onMount, tick } from 'svelte';
  import { get } from 'svelte/store';
  import { READING_FOCUS, type SetReadingFocus } from '../components/shell/reading-focus';
  import { Check, ChevronLeft, ChevronRight, Compass, Download, Layers, List, LoaderCircle, Maximize2, Minimize2, Pencil, RotateCw, Tags } from '@lucide/svelte';
  import { apiClient } from '../api';
  import { desktop } from '../client-sync';
  import type { Deck, DeckPreviewCard, DeckPreviewCardsResponse, DeckTag, GradedAnswer, PreviewAnswerResponse } from '../api';
  import type { CardImage } from '../card-image';
  import { readingFaceStyle, REVIEW_BACK_CSS, REVIEW_FRONT_CSS } from '../card-frame';
  import { formatNumber, formatRelativeChange, htmlToText } from '../format';
  import { localeStore, t } from '../i18n';
  import { newRoamSeed, readRoamBookmark, seededRoamDraw, shuffledPositions, type RoamBookmark } from '../roam-order';
  import { preloadRoamMedia, roamMediaURL } from '../roam-preload';
  import { roamShortcut, roamShortcutForEvent, type RoamShortcut } from '../roam-shortcuts';
  import { trackRoamDrag, type RoamDrag } from '../roam-drag';
  import { storedRoamSwipePercent, storedRoamTilt } from '../roam-preferences';
  import { withParam, withReturn } from '../return-to';
  import { navigate, replaceAddress, routeStore } from '../router';
  import CardFrame, { type CardFrameKey } from '../components/CardFrame.svelte';
  import Badge from '../components/ui/Badge.svelte';
  import Button from '../components/ui/Button.svelte';
  import TagTree from '../components/TagTree.svelte';
  import Dialog from '../components/ui/Dialog.svelte';
  import EmptyState from '../components/ui/EmptyState.svelte';
  import Page from '../components/ui/Page.svelte';
  import PageHeader from '../components/ui/PageHeader.svelte';
  import RoamImagePreview from '../components/RoamImagePreview.svelte';
  import Select from '../components/ui/Select.svelte';
  import Skeleton from '../components/ui/Skeleton.svelte';

  type Order = 'created' | 'random' | 'custom';
  type QuestionRow = { index: number; card: DeckPreviewCard; summary: string };
  type RememberedFace = { card: DeckPreviewCard; index: number; ready: boolean };
  const CHECKED_BACK_CSS = `${REVIEW_BACK_CSS}
    .answer-breakdown li[data-correct]::after { margin-inline-start: .5em; font-weight: 700; }
    .answer-breakdown li[data-correct="true"]::after { content: "✓"; color: light-dark(#047857, #6ee7b7); }
    .answer-breakdown li[data-correct="false"]::after { content: "✗"; color: light-dark(#be123c, #fda4af); }`;
  const DEFAULT_ORDER: Order = 'custom';

  // Cache only a few HTML-heavy pages when shuffle jumps around a large deck.
  const perPage = 20;
  const maxCachedPages = 6;
  const frameRenderTimeoutMs = 15_000;
  let pages = new Map<number, DeckPreviewCardsResponse>();
  const inFlightPages = new WeakMap<typeof pages, Map<number, Promise<DeckPreviewCardsResponse>>>();
  type DownloadMedia = { base: string; issuedAt: number; versions: Map<string, string> };
  let downloadedPages = new Map<number, DeckPreviewCardsResponse>();
  let downloadedMedia: DownloadMedia | null = null;
  let frameRevision = $state(0);
  type DownloadRevision = { revision: string; modified_at: string };
  let savedRevision: DownloadRevision | null = null;
  let revisionRequest: AbortController | null = null;
  let deckFreshness = $state<{ kind: 'latest' | 'unknown' } | { kind: 'modified' | 'detected'; at: number } | null>(null);
  let freshnessNow = $state(Date.now());
  let downloadRequest: AbortController | null = null;
  let savedDownloadState: 'idle' | 'done' | 'partial' = 'idle';
  let downloadState = $state<'idle' | 'cards' | 'media' | 'done' | 'partial' | 'error' | 'update_error'>('idle');
  let downloadCount = $state(0);
  let downloadTotal = $state(0);
  const downloading = $derived(downloadState === 'cards' || downloadState === 'media');
  let sequence: Generator<number, void> | null = null;
  let visited: number[] = [];
  let randomSeed = 0;
  let shufflePool: number | undefined;
  let returnCard: string | undefined;
  let requestToken = 0;
  let disposed = false;

  let decks = $state<Deck[]>([]);
  let deckId = $state('');
  let selectedTags = $state<string[]>([]);
  const downloadLabel = $derived(downloading ? 'common.cancel' :
    downloadState === 'done' || downloadState === 'partial' || downloadState === 'update_error'
      ? 'roam.download.update' : selectedTags.length ? 'roam.download.filtered' : 'roam.download.start');
  let tagsOpen = $state(false);
  let tagsLoading = $state(false);
  let tagsFailed = $state(false);
  let deckTags = $state<DeckTag[]>([]);
  let draftTags = $state<string[]>([]);
  let tagsRequest = 0;
  let questionsOpen = $state(false);
  let imagePreview = $state<CardImage | null>(null);
  let questionsLoading = $state(false);
  let questionsFailed = $state(false);
  let questionsPage = $state(0);
  let questionRows = $state<QuestionRow[]>([]);
  let jumpNumber = $state<number | undefined>();
  let questionsRequest = 0;
  const maxTags = 50;
  let order = $state<Order>(DEFAULT_ORDER);
  let decksLoading = $state(true);
  let decksFailed = $state(false);
  let cardLoading = $state(false);
  // Keep the previous card and footer in place while the next deck is fetched.
  let retainedProgress = $state<string | null>(null);
  let pendingCard = $state<DeckPreviewCard | null>(null);
  let pendingReady = $state(false);
  let warmCard = $state<DeckPreviewCard | null>(null);
  let warmReady = $state(false);
  let previousCard = $state<DeckPreviewCard | null>(null);
  let previousReady = $state(false);
  let neighbors = $state<Partial<Record<number, DeckPreviewCard>>>({});
  let swipe = $state<{ direction: number; armed: boolean; committed: boolean } | null>(null);
  let swipeOffset = 0;
  let dragThreshold = 0;
  let dragTilt = 0;
  let outgoingTilt = 0;
  let incomingTilt = 0;
  let swipeArrival = $state(false);
  const swipeGap = 12;
  let recent = $state<RememberedFace | null>(null);
  let displayedIndex = 0;
  let cardSurface = $state<HTMLDivElement>();
  let cardSlide: Animation | undefined;
  let dragSource: HTMLElement | undefined;
  let pendingIndex = 0;
  let pendingKeepPrevious = false;
  let bootstrapOpen = $state(Boolean(get(routeStore).query.deck));
  let bootstrapEpoch = $state(0);
  let bootstrapCardId = $state<string | null>(null);
  let cardShown = $state(false);
  let frameFallback: ReturnType<typeof setTimeout> | undefined;
  let cardFailed = $state(false);
  let card = $state<DeckPreviewCard | null>(null);
  let total = $state<number | null>(null);
  let cursor = $state(0);
  let back = $state(false);
  let preparedAnswer = $state<{ card: DeckPreviewCard; ready: boolean; requested: boolean } | null>(null);
  let draftAnswer: GradedAnswer | undefined;
  let needAnswer = $state(false);
  let checkedBack = $state<PreviewAnswerResponse | null>(null);
  let checkingAnswer = $state(false);
  let checkFailed = $state(false);
  let answerFrameVersion = $state(0);
  let answerTimeout: ReturnType<typeof setTimeout> | undefined;
  let skipPreparedAnswer: string | undefined;
  const initialScope = get(routeStore).query;
  let focusMode = $state(Boolean(initialScope.deck) && initialScope.focus !== '0');
  const setShellFocus = getContext<SetReadingFocus | undefined>(READING_FOCUS);
  $effect(() => {
    setShellFocus?.('roam', focusMode);
    return () => setShellFocus?.('roam', false);
  });

  const frameSlots = $derived.by(() => {
    const key = `bootstrap-${bootstrapEpoch}-${frameRevision}`;
    if (!card) return bootstrapOpen ? [{ key, card: null, answer: false }] : [];
    const cards = [card, pendingCard ?? warmCard, previousCard, recent?.card];
    const unique = new Map<string, DeckPreviewCard>();
    for (const item of cards) {
      if (item) {
        const slot = item.card_id === bootstrapCardId ? key : `card-${item.card_id}-${frameRevision}`;
        if (!unique.has(slot)) unique.set(slot, item);
      }
    }
    // Do not move a mounted iframe when a retained card becomes visible again.
    const slots = [...unique.entries()].map(([key, card]) => ({ key, card, answer: false }));
    if (preparedAnswer?.card === card) slots.push({ key: `answer-${card.card_id}-${answerFrameVersion}`, card, answer: true });
    return slots.sort((a, b) => a.key.localeCompare(b.key));
  });
  const neighbor = $derived(swipe ? neighbors[cursor + swipe.direction] : undefined);
  const neighborFrame = $derived(neighbor && (
    (pendingCard?.card_id === neighbor.card_id && pendingReady) ? pendingCard :
    (warmCard?.card_id === neighbor.card_id && warmReady) ? warmCard :
    (previousCard?.card_id === neighbor.card_id && previousReady) ? previousCard :
    (recent?.card.card_id === neighbor.card_id && recent.ready) ? recent.card : null));
  const selectedDeck = $derived(decks.find((deck) => deck.id === deckId));
  const deckRole = $derived(selectedDeck?.role);
  const progressLabel = $derived(total === null ? '' : $t('deck.preview.position', {
    current: formatNumber(total === 0 ? 0 : cursor + 1, $localeStore),
    total: formatNumber(total, $localeStore),
  }));
  const questionPageCount = $derived(Math.ceil((total ?? 0) / perPage));
  const validJump = $derived(jumpNumber !== undefined && Number.isInteger(jumpNumber) && jumpNumber >= 1 && jumpNumber <= (total ?? 0));
  const stableLoadingControl = $derived(cardLoading && card ? 'disabled:opacity-100' : undefined);
  const canOpenQuestions = $derived(!!card && !cardLoading && (total ?? 0) > 0);
  const canEdit = $derived(deckRole === 'owner' || deckRole === 'editor');
  const deckOptions = $derived(decks.map((deck) => ({ value: deck.id, label: deck.name })));
  const orders = $derived([
    { value: 'custom', label: $t('notes.order.custom') },
    { value: 'created', label: $t('roam.order.created') },
    { value: 'random', label: $t('roam.order.random') },
  ]);

  function parseOrder(value: string | undefined): Order {
    return value === 'created' || value === 'random' ? value : DEFAULT_ORDER;
  }

  function writeAddress(): void {
    const params = new URLSearchParams();
    if (deckId) params.set('deck', deckId);
    for (const tag of selectedTags) params.append('tag', tag);
    if (order !== DEFAULT_ORDER) params.set('order', order);
    if (deckId && cursor > 0) params.set('at', String(cursor + 1));
    if (deckId && !focusMode) params.set('focus', '0');
    if (deckId && returnCard) params.set('card', returnCard);
    if (deckId && order === 'random') {
      params.set('seed', String(randomSeed));
      if (shufflePool !== undefined) params.set('pool', String(shufflePool));
    }
    replaceAddress(params.size ? `/roam?${params}` : '/roam');
  }

  function setFocusMode(enabled: boolean): void {
    focusMode = enabled;
    if (deckId) {
      writeAddress();
    } else {
      const route = get(routeStore);
      if (route.query.deck) replaceAddress(withParam(route.path + route.search, 'focus', enabled ? '1' : '0'));
    }
  }

  function resetSession(bookmark: RoamBookmark = { index: 0 }, retainCard = false): void {
    clearDrag();
    cardSlide?.cancel();
    requestToken++;
    resetDownload();
    cancelRequestedAnswer();
    clearTimeout(frameFallback);
    pendingCard = null;
    recent = null;
    questionsOpen = false;
    imagePreview = null;
    questionsRequest++;
    clearWarmCard();
    pages = new Map();
    sequence = null;
    visited = [];
    randomSeed = bookmark.seed ?? newRoamSeed();
    shufflePool = bookmark.seed === undefined ? undefined : bookmark.pool;
    returnCard = bookmark.card;
    total = null;
    cursor = bookmark.index;
    if (!retainCard) {
      clearPreparedAnswer();
      if (!bootstrapOpen) bootstrapEpoch++;
      bootstrapOpen = true;
      bootstrapCardId = null;
      retainedProgress = null;
      card = null;
      cardShown = false;
      back = false;
    }
    cardFailed = false;
    cardLoading = false;
  }

  function scopeFromAddress(route = get(routeStore)) {
    return {
      deck: route.query.deck,
      order: parseOrder(route.query.order),
      bookmark: readRoamBookmark(route.query),
      tags: new URLSearchParams(route.search).getAll('tag').map((tag) => tag.trim()).filter(Boolean),
    };
  }

  async function loadDecks(): Promise<void> {
    decksLoading = true;
    decksFailed = false;
    const address = get(routeStore);
    const scope = scopeFromAddress(address);
    // The preview endpoint independently checks the reader role, so a deep link need not wait for the deck picker.
    const prefetched = scope.deck
      ? readSingle(scope.deck, scope.order, scope.tags, scope.order === 'random' ? 0 : scope.bookmark.index).catch(() => null)
      : undefined;
    try {
      const result = await apiClient.getDecks();
      if (disposed) return;
      decks = result.decks;
      const currentAddress = get(routeStore);
      const current = scopeFromAddress(currentAddress);
      order = current.order;
      if (current.deck && decks.some((deck) => deck.id === current.deck)) {
        focusMode = currentAddress.query.focus !== '0';
        selectDeck(current.deck, current.bookmark, current.tags, currentAddress.search === address.search ? prefetched : undefined);
      } else {
        bootstrapOpen = false;
        focusMode = false;
      }
    } catch {
      if (!disposed) {
        decksFailed = true;
        bootstrapOpen = false;
        focusMode = false;
      }
    } finally {
      if (!disposed) decksLoading = false;
    }
  }

  function selectDeck(value: string, bookmark: RoamBookmark = { index: 0 }, tags: string[] = [], prefetched?: Promise<DeckPreviewCardsResponse | null>): void {
    if (value === deckId || !decks.some((deck) => deck.id === value)) return;
    if (card) retainedProgress ??= progressLabel;
    deckId = value;
    selectedTags = tags;
    resetSession(bookmark, retainedProgress !== null);
    writeAddress();
    void show(bookmark.index, true, prefetched);
  }

  async function openTags(): Promise<void> {
    if (!deckId) return;
    const request = ++tagsRequest;
    tagsOpen = true;
    tagsLoading = true;
    tagsFailed = false;
    draftTags = [...selectedTags];
    try {
      const result = await apiClient.getDeckTags(deckId);
      if (!disposed && request === tagsRequest) deckTags = result.tags;
    } catch {
      if (!disposed && request === tagsRequest) tagsFailed = true;
    } finally {
      if (!disposed && request === tagsRequest) tagsLoading = false;
    }
  }

  function applyTags(): void {
    tagsOpen = false;
    if (draftTags.length === selectedTags.length && draftTags.every((tag) => selectedTags.includes(tag))) return;
    selectedTags = [...draftTags];
    resetSession();
    writeAddress();
    void show(0);
  }

  function selectOrder(value: string): void {
    const next = parseOrder(value);
    if (next === order) return;
    order = next;
    resetSession();
    writeAddress();
    if (deckId) void show(0);
  }

  function position(index: number, count: number, mode: Order): number | undefined {
    if (mode !== 'random') return index;
    // Note edits can add cards. Append them to the session instead of shuffling the cards already in it again.
    shufflePool = Math.min(shufflePool ?? count, count);
    if (index >= shufflePool) return index;
    sequence ??= shuffledPositions(shufflePool, seededRoamDraw(randomSeed));
    while (visited.length <= index) {
      const next = sequence.next();
      if (next.done) return undefined;
      visited.push(next.value);
    }
    return visited[index];
  }

  function indexOfOffset(offset: number, count: number, mode: Order): number {
    if (mode !== 'random' || shufflePool === undefined || offset >= shufflePool) return offset;
    const seen = visited.indexOf(offset);
    if (seen >= 0) return seen;
    for (let index = visited.length; index < shufflePool; index++) {
      if (position(index, count, mode) === offset) return index;
    }
    return offset;
  }

  function cancelDownload(): void {
    downloadRequest?.abort();
    downloadRequest = null;
    downloadState = savedDownloadState;
  }

  function resetDownload(): void {
    savedDownloadState = 'idle';
    cancelDownload();
    downloadedPages = new Map();
    downloadedMedia = null;
    savedRevision = null;
    revisionRequest?.abort();
    revisionRequest = null;
    deckFreshness = null;
  }

  async function checkDownloadedRevision(): Promise<void> {
    freshnessNow = Date.now();
    if (!savedRevision || downloading || revisionRequest || document.hidden) return;
    const previous = savedRevision;
    const request = new AbortController();
    revisionRequest = request;
    try {
      const current = await apiClient.deckPreviewStatus(deckId, request.signal);
      if (request.signal.aborted || savedRevision !== previous) return;
      if (current.revision === previous.revision) {
        deckFreshness = { kind: 'latest' };
      } else if (Date.parse(current.modified_at) > Date.parse(previous.modified_at)) {
        deckFreshness = { kind: 'modified', at: Date.parse(current.modified_at) };
      } else if (deckFreshness?.kind !== 'detected') {
        // Reordering and some media changes have no durable modification timestamp.
        deckFreshness = { kind: 'detected', at: freshnessNow };
      }
    } catch {
      if (!request.signal.aborted && savedRevision === previous) deckFreshness = { kind: 'unknown' };
    } finally {
      if (revisionRequest === request) revisionRequest = null;
    }
  }

  function applyDownload(cache: Map<number, DeckPreviewCardsResponse>, offsets: Map<string, number>, count: number, mediaChanged: boolean): void {
    const currentID = card?.card_id;
    downloadedPages = cache;
    // In-flight navigation and old preloaded frames must not bring back a deleted or edited card.
    clearDrag();
    cardSlide?.cancel();
    requestToken++;
    clearTimeout(frameFallback);
    pages = new Map();
    pendingCard = null;
    recent = null;
    clearWarmCard();
    questionsRequest++;
    questionsOpen = false;
    imagePreview = null;
    retainedProgress = null;
    returnCard = undefined;
    cardLoading = false;
    cardFailed = false;
    checkingAnswer = false;
    checkFailed = false;
    cancelRequestedAnswer();
    if (shufflePool !== undefined && count < shufflePool) {
      shufflePool = count;
      sequence = null;
      visited = [];
    }
    total = count;
    const offset = currentID ? offsets.get(currentID) : undefined;
    cursor = count === 0 ? 0 : offset === undefined
      ? Math.min(cursor, count - 1)
      : indexOfOffset(offset, count, order);
    const target = position(cursor, count, order);
    const next = count > 0 && target !== undefined
      ? cache.get(Math.floor(target / perPage) + 1)?.cards[target % perPage]
      : undefined;
    if (!mediaChanged && next && card && cardShown && JSON.stringify(next) === JSON.stringify(card)) {
      displayedIndex = cursor;
      prepareNearbyFrames();
    } else {
      clearPreparedAnswer();
      frameRevision++;
      card = next ?? null;
      displayedIndex = cursor;
      cardShown = false;
      back = false;
      bootstrapOpen = false;
    }
    writeAddress();
  }

  async function downloadDeck(): Promise<void> {
    if (downloading) {
      cancelDownload();
      return;
    }
    if (!deckId || total === null || cardLoading) return;
    const request = new AbortController();
    downloadRequest = request;
    revisionRequest?.abort();
    revisionRequest = null;
    const { signal } = request;
    const id = deckId;
    const tags = [...selectedTags];
    const sort = order === 'custom' ? 'custom' : 'created';
    const cache = new Map<number, DeckPreviewCardsResponse>();
    const batchSize = perPage * 5;
    const offsets = new Map<string, number>();
    const previous = downloadedMedia;
    let count = total;
    downloadCount = 0;
    downloadTotal = count;
    downloadState = 'cards';
    try {
      // Reuse the previous token's URLs for unchanged media, but renew well before its expiry.
      const [revision, media] = await Promise.all([
        apiClient.deckPreviewStatus(id, signal),
        apiClient.deckPreviewMedia(id, signal).catch(() => null),
      ]);
      if (signal.aborted) return;
      const now = Date.now();
      const reuseBase = Boolean(media?.media_base && previous && now - previous.issuedAt < 60 * 60 * 1000);
      const base = reuseBase ? previous!.base : media?.media_base ?? '';
      const versions = new Map<string, string>();
      for (let page = 1; page === 1 || page <= Math.ceil(count / batchSize); page++) {
        const batch = await apiClient.deckPreviewCards(id, { page, perPage: batchSize, sort, tags }, { frame: true, signal });
        if (signal.aborted) return;
        if (page === 1) {
          count = batch.total;
          downloadTotal = count;
        }
        if (batch.total !== count || batch.page !== page || batch.per_page !== batchSize ||
          batch.cards.length !== Math.min(batchSize, count - (page - 1) * batchSize)) {
          throw new Error('Roam deck changed while downloading');
        }
        for (const item of batch.cards) {
          if (offsets.has(item.card_id)) throw new Error('Duplicate card while downloading');
          offsets.set(item.card_id, offsets.size);
          if (base) {
            item.front.media_base = base;
            item.back.media_base = base;
          }
        }
        for (let index = 0; index < batch.cards.length; index += perPage) {
          const at = (page - 1) * (batchSize / perPage) + (index / perPage) + 1;
          cache.set(at, { cards: batch.cards.slice(index, index + perPage), total: count, page: at, per_page: perPage, sort });
        }
        downloadCount = offsets.size;
      }
      let failedMedia = media === null;
      const files = (media?.files ?? []).filter(({ name, version }) => {
        if (!reuseBase || previous?.versions.get(name) !== version) return true;
        versions.set(name, version);
        return false;
      });
      downloadCount = 0;
      downloadTotal = files.length;
      downloadState = 'media';
      let next = 0;
      const worker = async () => {
        while (!signal.aborted && next < files.length) {
          const { name, version } = files[next++]!;
          try {
            const url = roamMediaURL(base, name, window.location.origin);
            if (!url) throw new Error('Invalid deck media URL');
            await preloadRoamMedia(url, signal, reuseBase);
            versions.set(name, version);
          } catch {
            failedMedia = true;
          }
          if (!signal.aborted) downloadCount++;
        }
      };
      await Promise.all(Array.from({ length: Math.min(3, files.length) }, worker));
      if (signal.aborted) return;
      const confirmed = await apiClient.deckPreviewStatus(id, signal);
      if (signal.aborted) return;
      if (confirmed.revision !== revision.revision) throw new Error('Roam deck changed during download');
      savedRevision = confirmed;
      deckFreshness = { kind: 'latest' };
      downloadedMedia = base ? { base, issuedAt: reuseBase ? previous!.issuedAt : now, versions } : null;
      const mediaChanged = reuseBase && files.some(({ name, version }) => versions.get(name) === version);
      applyDownload(cache, offsets, count, mediaChanged);
      savedDownloadState = failedMedia ? 'partial' : 'done';
      downloadState = savedDownloadState;
    } catch {
      if (!signal.aborted) downloadState = savedDownloadState === 'idle' ? 'error' : 'update_error';
    } finally {
      if (downloadRequest === request) downloadRequest = null;
    }
  }

  // A single-card page lets the first face render before the batch is fetched.
  function readSingle(deck: string, mode: Order, tags: string[], offset: number): Promise<DeckPreviewCardsResponse> {
    return apiClient.deckPreviewCards(deck, {
      page: offset + 1, perPage: 1, sort: mode === 'custom' ? 'custom' : 'created', tags,
    }, { frame: true });
  }

  async function readPage(deck: string, mode: Order, tags: string[], page: number, cache: Map<number, DeckPreviewCardsResponse>): Promise<DeckPreviewCardsResponse> {
    const saved = (cache === pages ? downloadedPages.get(page) : undefined) ?? cache.get(page);
    if (saved) return saved;
    let requests = inFlightPages.get(cache);
    if (!requests) {
      requests = new Map();
      inFlightPages.set(cache, requests);
    }
    const existing = requests.get(page);
    if (existing) return existing;
    const request = apiClient.deckPreviewCards(deck, {
      page, perPage, sort: mode === 'custom' ? 'custom' : 'created', tags,
    }, { frame: true }).then((result) => {
      if (cache.size === maxCachedPages) {
        const oldest = cache.keys().next().value;
        if (oldest !== undefined) cache.delete(oldest);
      }
      cache.set(page, result);
      return result;
    }).finally(() => requests.delete(page));
    requests.set(page, request);
    return request;
  }

  function clearWarmCard(): void {
    warmCard = null;
    warmReady = false;
    previousCard = null;
    previousReady = false;
    neighbors = {};
  }

  function canStage(face: DeckPreviewCard['front']): boolean {
    // A hidden frame must not run card scripts or keep playing media after a navigation.
    return !face.av_tags?.length &&
      !/<(?:script|audio|video|iframe|object|embed|svg)\b|\son[\w:-]+\s*=|javascript:|\[sound:|data-av-/i.test(face.html);
  }

  function cancelRequestedAnswer(): void {
    clearTimeout(answerTimeout);
    if (preparedAnswer) preparedAnswer.requested = false;
  }

  function clearPreparedAnswer(): void {
    cancelRequestedAnswer();
    preparedAnswer = null;
    skipPreparedAnswer = undefined;
    draftAnswer = undefined;
    needAnswer = false;
    checkedBack = null;
    checkingAnswer = false;
    checkFailed = false;
  }

  function prepareAnswer(): void {
    if (!card || cardLoading || back || preparedAnswer || skipPreparedAnswer === card.card_id) return;
    if (canStage(card.front) && canStage(checkedBack?.back ?? card.back)) {
      // Keep both faces in separate sandboxes so a flip does not rebuild the DOM.
      preparedAnswer = { card, ready: false, requested: false };
    }
  }

  function revealPreparedAnswer(): void {
    if (cardLoading || !cardShown || !preparedAnswer?.ready || !preparedAnswer.requested) return;
    cancelRequestedAnswer();
    back = true;
  }

  function answerShown(rendered: DeckPreviewCard): void {
    if (preparedAnswer?.card !== rendered) return;
    preparedAnswer.ready = true;
    revealPreparedAnswer();
  }

  function prepareNearbyFrames(): void {
    if (cardShown) prepareAnswer();
    void prepareNeighbor(1);
    void prepareNeighbor(-1);
  }

  async function prepareNeighbor(direction: number): Promise<void> {
    const index = cursor + direction;
    if (disposed || cardLoading || !cardShown || total === null || index < 0 || index >= total || neighbors[index]) return;
    const token = requestToken;
    const offset = position(index, total, order);
    if (offset === undefined) return;
    try {
      const page = await readPage(deckId, order, selectedTags, Math.floor(offset / perPage) + 1, pages);
      if (disposed || token !== requestToken || page.total !== total || neighbors[index]) return;
      const next = page.cards[offset % perPage];
      if (!next || next.card_id === card?.card_id) return;
      neighbors[index] = next;
      if (!canStage(next.front) || recent?.card.card_id === next.card_id) return;
      if (direction === 1) {
        warmCard = next;
        warmReady = false;
      } else {
        previousCard = next;
        previousReady = false;
      }
    } catch {
      // Prefetch is best effort; navigation still retries the normal request.
    }
  }

  function openQuestions(): void {
    if (!canOpenQuestions) return;
    questionsOpen = true;
    jumpNumber = cursor + 1;
    void loadQuestions(Math.floor(cursor / perPage));
  }

  async function loadQuestions(page: number): Promise<void> {
    const count = total;
    if (count === null || count <= 0 || page < 0 || page >= Math.ceil(count / perPage)) return;
    const token = ++questionsRequest;
    const deck = deckId;
    const mode = order;
    const tags = selectedTags;
    const cache = pages;
    const start = page * perPage;
    questionsPage = page;
    questionsLoading = true;
    questionsFailed = false;
    questionRows = [];

    const groups = new Map<number, { index: number; offset: number }[]>();
    for (let index = start; index < Math.min(start + perPage, count); index++) {
      const offset = position(index, count, mode);
      if (offset === undefined) continue;
      const batch = Math.floor(offset / perPage) + 1;
      const entries = groups.get(batch) ?? [];
      entries.push({ index, offset });
      groups.set(batch, entries);
    }
    const current = () => !disposed && questionsOpen && token === questionsRequest && cache === pages;
    try {
      const rows: QuestionRow[] = [];
      const batches = [...groups.entries()];
      // Random order can scatter one preview page across the deck. Read isolated cards
      // individually where possible instead of downloading an entire batch for each.
      for (let start = 0; start < batches.length; start += 4) {
        await Promise.all(batches.slice(start, start + 4).map(async ([batch, entries]) => {
          const offset = entries[0]!.offset;
          let single = mode === 'random' && entries.length === 1 &&
            !downloadedPages.has(batch) && !cache.has(batch) && !inFlightPages.get(cache)?.has(batch)
            ? await readSingle(deck, mode, tags, offset)
            : null;
          if (single && single.page !== offset + 1) single = null;
          if (!current()) return;
          const result = single ?? await readPage(deck, mode, tags, batch, cache);
          if (!current()) return;
          if (result.total !== count) throw new Error('Roaming question scope changed');
          for (const entry of entries) {
            const card = result.cards[single ? 0 : entry.offset % perPage];
            if (!card) throw new Error('Missing roaming question');
            rows.push({ index: entry.index, card, summary: htmlToText(card.front.html).slice(0, 240) });
          }
        }));
        if (!current()) return;
      }
      questionRows = rows.sort((a, b) => a.index - b.index);
    } catch {
      if (current()) questionsFailed = true;
    } finally {
      if (current()) questionsLoading = false;
    }
  }

  function jumpToQuestion(index: number, previewCard?: DeckPreviewCard): void {
    questionsOpen = false;
    goTo(index, previewCard);
  }

  function currentBookmark(index = cursor): RoamBookmark {
    return { index, seed: randomSeed, pool: shufflePool, card: returnCard };
  }

  async function show(requestedIndex: number, retryOnChange = true, prefetched?: Promise<DeckPreviewCardsResponse | null>, previewCard?: DeckPreviewCard): Promise<void> {
    // Keep a committed swipe at its release position until the target sandbox is ready.
    if (!swipe?.committed) clearDrag();
    cardSlide?.cancel();
    const token = ++requestToken;
    checkingAnswer = false;
    checkFailed = false;
    cancelRequestedAnswer();
    const deck = deckId;
    const mode = order;
    const tags = selectedTags;
    const cache = pages;
    cardLoading = true;
    cardFailed = false;
    const retainCard = retainedProgress !== null;
    const rememberOutgoing = retainCard && total !== null;
    if (!retainCard) {
      card = null;
      cardShown = false;
      back = false;
    }
    try {
      // Shuffle needs the total before mapping its position; a one-card probe provides it cheaply.
      const first = total === null
        ? (prefetched ? await prefetched : null) ?? await readSingle(deck, mode, tags, mode === 'random' ? 0 : requestedIndex)
        : null;
      const count = total ?? first?.total ?? 0;
      if (token !== requestToken) return;
      total = count;
      if (count === 0) {
        bootstrapOpen = false;
        clearPreparedAnswer();
        recent = null;
        clearWarmCard();
        card = null;
        cardShown = false;
        back = false;
        cursor = 0;
        returnCard = undefined;
        writeAddress();
        return;
      }
      let index = Math.min(requestedIndex, count - 1);
      const offset = position(index, count, mode);
      if (offset === undefined) throw new Error('Missing roam position');
      async function readAt(at: number): Promise<{ card: DeckPreviewCard | undefined; total: number }> {
        if (first) {
          const single = first.page === at + 1 ? first : await readSingle(deck, mode, tags, at);
          if (single.page === at + 1) return { card: single.cards[0], total: single.total };
          // Extremely large offsets can exceed the API's page-number cap for single-card pages.
        }
        const page = await readPage(deck, mode, tags, Math.floor(at / perPage) + 1, cache);
        return { card: page.cards[at % perPage], total: page.total };
      }

      const known = previewCard ?? (recent?.index === index ? recent.card : undefined);
      const result = known && !first ? { card: known, total: count } : await readAt(offset);
      if (token !== requestToken) return;
      // If a card was added or removed during navigation, the old positions no longer address the same deck.
      if (result.total !== count) {
        if (!retryOnChange) throw new Error('Roam deck changed again while loading');
        resetSession(currentBookmark(index), retainCard);
        await show(index, false);
        return;
      }
      let selected = result.card;
      if (returnCard && selected?.card_id !== returnCard) {
        const { position: rank } = await apiClient.deckPreviewCardPosition(deck, returnCard, mode === 'custom' ? 'custom' : 'created', tags);
        if (token !== requestToken) return;
        if (rank !== null) {
          const resolved = rank - 1;
          const page = resolved >= 0 && resolved < count
            ? await readAt(resolved)
            : null;
          if (token !== requestToken) return;
          const match = page?.card;
          if (match?.card_id !== returnCard) {
            // Another edit can move the card between reading its rank and fetching that page.
            if (!retryOnChange) throw new Error('Roam return card changed again while loading');
            resetSession(currentBookmark(index), retainCard);
            await show(index, false);
            return;
          }
          selected = match;
          index = indexOfOffset(resolved, count, mode);
        }
      }
      if (!selected) throw new Error('Missing roam card');
      returnCard = undefined;
      const remembered = recent?.card.card_id === selected.card_id ? recent : null;
      const warmed = warmCard?.card_id === selected.card_id ? warmCard : previousCard?.card_id === selected.card_id ? previousCard : null;
      const nextFace = remembered?.card ?? warmed ?? selected;
      if (swipe?.committed) neighbors[index] = nextFace;
      const preRendered = remembered?.ready ?? (warmed !== null && (warmed === warmCard ? warmReady : previousReady));
      if (retainCard && card?.card_id !== selected.card_id && !preRendered) {
        // A separate frame prevents scripts on one card from surviving into the next.
        pendingKeepPrevious = rememberOutgoing;
        pendingIndex = index;
        pendingReady = false;
        pendingCard = nextFace;
        const next = pendingCard;
        frameFallback = setTimeout(() => failPendingCard(next), frameRenderTimeoutMs);
      } else {
        if (bootstrapOpen) {
          bootstrapCardId = selected.card_id;
          bootstrapOpen = false;
        }
        if (swipe?.committed && !(await completeSwipe(token))) return;
        activateCard(nextFace, index, preRendered, rememberOutgoing);
        cursor = index;
        writeAddress();
      }
      if (!pendingCard) clearWarmCard();
    } catch {
      if (token === requestToken) {
        clearDrag();
        bootstrapOpen = false;
        clearPreparedAnswer();
        recent = null;
        clearWarmCard();
        card = null;
        cardShown = false;
        cardFailed = true;
      }
    } finally {
      if (token === requestToken && !pendingCard) {
        retainedProgress = null;
        cardLoading = false;
        prepareNearbyFrames();
      }
    }
  }

  function canDrag() {
    return !!card && cardShown && !cardLoading && !questionsOpen && !tagsOpen && !imagePreview && !checkingAnswer && !preparedAnswer?.requested;
  }

  function clearDrag() {
    dragSource = undefined;
    swipe = null;
    swipeOffset = 0;
    cardSurface?.style.removeProperty('transform');
    cardSurface?.style.removeProperty('--roam-active-tilt');
    cardSurface?.style.removeProperty('--roam-neighbor-tilt');
    outgoingTilt = 0;
    incomingTilt = 0;
    if (cardSurface) delete cardSurface.dataset.roamDragging;
  }

  function handleDrag(message: RoamDrag, source: HTMLElement) {
    const surface = cardSurface;
    if (!surface) return;
    if (message.phase === 'start') {
      if (!canDrag() || dragSource || (source instanceof HTMLIFrameElement && document.activeElement !== source)) return;
      cardSlide?.cancel();
      clearDrag();
      dragSource = source;
      surface.dataset.roamDragging = 'true';
      dragThreshold = surface.clientWidth * storedRoamSwipePercent() / 100;
      dragTilt = surface.clientHeight > window.innerHeight || window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : storedRoamTilt();
    }
    if (dragSource !== source) return;
    const direction = message.delta < 0 ? 1 : -1;
    const available = total !== null && cursor + direction >= 0 && cursor + direction < total;
    const armed = available && Math.abs(message.delta) >= dragThreshold;
    if (message.phase !== 'cancel') {
      const limit = surface.clientWidth * 0.78;
      const distance = Math.max(-limit, Math.min(limit, message.delta));
      swipeOffset = available ? distance : distance * 0.18;
      if (!swipe || swipe.direction !== direction || swipe.armed !== armed) {
        swipe = available ? { direction, armed, committed: false } : null;
      }
      surface.style.transform = `translateX(${swipeOffset}px)`;
      const progress = Math.min(1, Math.abs(swipeOffset) / surface.clientWidth);
      outgoingTilt = Math.sign(swipeOffset) * dragTilt * Math.min(1, Math.abs(swipeOffset) / dragThreshold);
      incomingTilt = -Math.sign(swipeOffset) * dragTilt * (1 - progress);
      surface.style.setProperty('--roam-active-tilt', `${outgoingTilt}deg`);
      surface.style.setProperty('--roam-neighbor-tilt', `${incomingTilt}deg`);
    }
    if (message.phase === 'start' || message.phase === 'move') return;
    dragSource = undefined;
    delete surface.dataset.roamDragging;
    if (message.phase === 'end' && canDrag() && armed && swipe) {
      swipe.committed = true;
      move(direction);
      return;
    }
    const dragged = surface.style.transform;
    if (dragged && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      const animation = surface.animate([
        { transform: dragged, '--roam-active-tilt': `${outgoingTilt}deg`, '--roam-neighbor-tilt': `${incomingTilt}deg` },
        { transform: 'none', '--roam-active-tilt': '0deg', '--roam-neighbor-tilt': '0deg' },
      ], {
        duration: 180,
        easing: 'cubic-bezier(0.16, 1, 0.3, 1)',
      });
      cardSlide = animation;
      surface.style.removeProperty('transform');
      surface.style.removeProperty('--roam-active-tilt');
      surface.style.removeProperty('--roam-neighbor-tilt');
      void animation.finished.then(() => { if (cardSlide === animation) clearDrag(); }).catch(() => {});
    } else {
      clearDrag();
    }
  }

  async function completeSwipe(token: number): Promise<boolean> {
    const surface = cardSurface;
    if (swipe?.committed && surface && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      // The neighboring paper travels with the outgoing paper. Keep both visible until the ready face takes over.
      const target = -(surface.offsetWidth + swipeGap) * swipe.direction;
      const animation = surface.animate([
        { transform: `translateX(${swipeOffset}px)`, '--roam-active-tilt': `${outgoingTilt}deg`, '--roam-neighbor-tilt': `${incomingTilt}deg` },
        { transform: `translateX(${target}px)`, '--roam-active-tilt': `${-swipe.direction * dragTilt}deg`, '--roam-neighbor-tilt': '0deg' },
      ], { duration: 200, easing: 'cubic-bezier(0.16, 1, 0.3, 1)', fill: 'forwards' });
      cardSlide = animation;
      await animation.finished.catch(() => {});
      if (token !== requestToken || disposed) return false;
      animation.cancel();
    }
    return token === requestToken && !disposed;
  }

  $effect(() => {
    const surface = cardSurface;
    if (!surface) return;
    const gesture = trackRoamDrag(surface, canDrag, message => handleDrag(message, surface));
    return gesture.destroy;
  });

  async function slideIntoPlace(direction: number, token: number): Promise<void> {
    // The already-rendered face is visible after the DOM update. Motion never delays activation.
    await tick();
    const surface = cardSurface;
    if (disposed || token !== requestToken || !surface || typeof surface.animate !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    cardSlide?.cancel();
    const distance = Math.min(120, surface.clientWidth * 0.2) * direction;
    const rotation = surface.clientHeight > window.innerHeight ? 0 : storedRoamTilt() * direction;
    cardSlide = surface.animate([
      { transform: `translateX(${distance}px) rotate(${rotation}deg) scale(0.985)`, opacity: 0.78 },
      { transform: 'none', opacity: 1 },
    ], { duration: 240, easing: 'cubic-bezier(0.16, 1, 0.3, 1)' });
  }

  function activateCard(next: DeckPreviewCard, index: number, shown: boolean, rememberOutgoing: boolean): void {
    const previous = card;
    const direction = previous && previous.card_id !== next.card_id && rememberOutgoing ? Math.sign(index - displayedIndex) : 0;
    if (previous && previous.card_id !== next.card_id) {
      const frontStillRendered = !back || preparedAnswer?.card === previous;
      recent = rememberOutgoing && cardShown && !previous.machine_graded && !previous.type_in && canStage(previous.front) && (!back || canStage(previous.back))
        ? { card: previous, index: displayedIndex, ready: frontStillRendered }
        : null;
    }
    if (next !== previous) clearPreparedAnswer();
    card = next;
    displayedIndex = index;
    cardShown = shown;
    back = false;
    if (rememberOutgoing) window.scrollTo({ top: 0 });
    swipeArrival = swipe?.committed ?? false;
    clearDrag();
    if (direction && !swipeArrival) void slideIntoPlace(direction, requestToken);
  }

  function frameShown(rendered: DeckPreviewCard): void {
    if (rendered === pendingCard) {
      if (pendingReady) return;
      pendingReady = true;
      if (rendered === warmCard) warmReady = true;
      if (rendered === previousCard) previousReady = true;
      void revealPendingCard(rendered);
    } else if (rendered === warmCard) {
      warmReady = true;
    } else if (rendered === previousCard) {
      previousReady = true;
    } else if (rendered === card) {
      cardShown = true;
      revealPreparedAnswer();
      prepareNearbyFrames();
    } else if (rendered === recent?.card) {
      recent.ready = true;
    }
  }

  async function revealPendingCard(rendered: DeckPreviewCard): Promise<void> {
    if (disposed || pendingCard !== rendered) return;
    clearTimeout(frameFallback);
    if (swipe?.committed && (!(await completeSwipe(requestToken)) || pendingCard !== rendered)) return;
    activateCard(rendered, pendingIndex, true, pendingKeepPrevious);
    clearWarmCard();
    cursor = pendingIndex;
    pendingCard = null;
    retainedProgress = null;
    cardLoading = false;
    writeAddress();
    prepareNearbyFrames();
  }

  function failPendingCard(rendered: DeckPreviewCard): void {
    if (disposed || pendingCard !== rendered) return;
    // An unresponsive sandbox must never replace the visible card with a blank one.
    // Keep the requested position for the existing retry action.
    cursor = pendingIndex;
    pendingCard = null;
    clearDrag();
    clearWarmCard();
    clearPreparedAnswer();
    recent = null;
    card = null;
    cardShown = false;
    retainedProgress = null;
    cardLoading = false;
    cardFailed = true;
    writeAddress();
  }

  function goTo(index: number, previewCard?: DeckPreviewCard): void {
    if (cardLoading || total === null || index < 0 || index >= total) return;
    if (index === cursor) {
      if (back) flipCard();
      return;
    }
    if (card) retainedProgress = progressLabel;
    void show(index, true, undefined, previewCard);
  }

  function move(delta: number): void {
    goTo(cursor + delta);
  }

  function hasAnswer(value: GradedAnswer | undefined): value is GradedAnswer {
    if (value === undefined) return false;
    if (typeof value === 'string') return value.trim().length > 0;
    if (Array.isArray(value)) return value.some((part) => typeof part === 'number' || part.trim().length > 0);
    return true;
  }

  function submitAnswer(): void {
    if (!card || back || !cardShown || cardLoading || checkingAnswer || preparedAnswer?.requested) return;
    if (!hasAnswer(draftAnswer)) {
      needAnswer = true;
      return;
    }
    void flipCard();
  }

  async function flipCard(): Promise<void> {
    if (!card || !cardShown || cardLoading || checkingAnswer) return;
    clearDrag();
    if (preparedAnswer?.requested) {
      cancelRequestedAnswer();
      return;
    }
    needAnswer = false;
    const current = card;
    const token = requestToken;
    if (!back && (current.machine_graded || current.type_in)) {
      const value = draftAnswer;
      const stillCurrent = () => !disposed && token === requestToken && current === card;
      checkFailed = false;
      if (hasAnswer(value)) {
        checkingAnswer = true;
        try {
          const result = await apiClient.checkPreviewAnswer(deckId, current.card_id, value);
          if (!stillCurrent() || JSON.stringify(draftAnswer) !== JSON.stringify(value)) return;
          replaceCheckedBack(result);
        } catch {
          if (stillCurrent()) checkFailed = true;
          return;
        } finally {
          if (stillCurrent()) checkingAnswer = false;
        }
      } else if (checkedBack) {
        replaceCheckedBack(null);
      }
    }
    flipFace();
  }

  function replaceCheckedBack(feedback: PreviewAnswerResponse | null): void {
    cancelRequestedAnswer();
    preparedAnswer = null;
    checkedBack = feedback;
    // The same feedback HTML can result from different attempts, but the new show still needs an acknowledgement.
    answerFrameVersion++;
  }

  function flipFace(): void {
    if (!card) return;
    swipeArrival = false;
    if (!back) prepareAnswer();
    if (preparedAnswer?.card === card) {
      if (back) {
        back = false;
      } else if (preparedAnswer.requested) {
        cancelRequestedAnswer();
      } else if (preparedAnswer.ready && cardShown) {
        back = true;
      } else {
        const pending = preparedAnswer;
        pending.requested = true;
        // If the speculative frame never answers, allow the non-speculative flip.
        answerTimeout = setTimeout(() => {
          if (disposed || cardLoading || preparedAnswer !== pending || !pending.requested) return;
          skipPreparedAnswer = pending.card.card_id;
          preparedAnswer = null;
          cardShown = false;
          back = true;
        }, frameRenderTimeoutMs);
      }
      return;
    }
    cardShown = false;
    if (back) draftAnswer = undefined;
    back = !back;
  }

  function editCard(): void {
    if (!cardLoading && canEdit && card?.edit_href) {
      const resume = withParam(window.location.pathname + window.location.search, 'card', card.card_id);
      replaceAddress(resume);
      navigate(withReturn(card.edit_href, resume));
    }
  }

  function runShortcut(action: RoamShortcut): void {
    switch (action) {
      case 'flip': flipCard(); break;
      case 'previous': move(-1); break;
      case 'next': move(1); break;
      case 'edit': editCard(); break;
    }
  }

  function onWindowKey(event: KeyboardEvent): void {
    if (tagsOpen || questionsOpen || imagePreview) return;
    if (focusMode && event.key === 'Escape' && !event.defaultPrevented && !event.isComposing
      && !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
      event.preventDefault();
      if (!event.repeat) setFocusMode(false);
      return;
    }
    if (!card || cardLoading) return;
    const action = roamShortcutForEvent(event);
    if (!action || (action === 'edit' && !canEdit)) return;
    event.preventDefault();
    if (!event.repeat) runShortcut(action);
  }

  function onFrameKey(message: CardFrameKey): void {
    if (!card || cardLoading || questionsOpen || imagePreview || message.alt || message.ctrl || message.meta || message.shift) return;
    const focused = document.activeElement;
    // Untrusted card scripts can send messages even when their iframe does not have the keyboard.
    if (!(focused instanceof HTMLIFrameElement) || !focused.hasAttribute('data-card-frame')) return;
    if (focusMode && message.key === 'Escape') {
      setFocusMode(false);
      return;
    }
    if (message.key === 'Enter' && !back && (card.machine_graded || card.type_in)) {
      submitAnswer();
      return;
    }
    const action = roamShortcut(message.key);
    if (action) runShortcut(action);
  }

  function retryCards(): void {
    const bookmark = currentBookmark();
    resetSession(bookmark);
    void show(bookmark.index);
  }

  onMount(() => {
    void loadDecks();
    const revisionTimer = window.setInterval(() => void checkDownloadedRevision(), 30_000);
    window.addEventListener('focus', checkDownloadedRevision);
    document.addEventListener('visibilitychange', checkDownloadedRevision);
    return () => {
      window.clearInterval(revisionTimer);
      window.removeEventListener('focus', checkDownloadedRevision);
      document.removeEventListener('visibilitychange', checkDownloadedRevision);
      revisionRequest?.abort();
      disposed = true;
      clearDrag();
      cardSlide?.cancel();
      downloadRequest?.abort();
      requestToken++;
      clearTimeout(frameFallback);
      clearTimeout(answerTimeout);
    };
  });
</script>

{#snippet cardHeading(faceCard: DeckPreviewCard | undefined, active: boolean, showingBack: boolean)}
  <div class="mb-3 flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border pb-3">
    <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-2">
      <h2 class="shrink-0 text-xs font-medium text-muted-foreground" data-testid={active ? 'roam-side' : undefined}>
        {#if !active && swipe}
          {formatNumber(cursor + swipe.direction + 1, $localeStore)} · {$t(swipe.direction === 1 ? 'roam.next' : 'roam.previous')}
        {:else}
          {$t(showingBack ? 'deck.preview.side.back' : 'deck.preview.side.front')}
        {/if}
      </h2>
      {#if active && showingBack && faceCard?.tags?.length}
        <ul aria-label={$t('roam.tags.label')} class="flex min-w-0 flex-wrap gap-1.5" data-testid="roam-card-tags">
          {#each faceCard.tags as tag (tag)}
            <li class="max-w-full break-all rounded-full border border-border px-2 py-0.5 text-xs text-muted-foreground">{tag}</li>
          {/each}
        </ul>
      {/if}
    </div>
    {#if canEdit && faceCard?.edit_href}
      <Button variant="outline" size="xs" disabled={!active || cardLoading} class={active ? stableLoadingControl : 'disabled:opacity-100'} testId={active ? 'roam-edit' : undefined} onclick={active ? editCard : undefined}>
        <Pencil class="size-3.5" aria-hidden="true" />
        {$t('review.edit')}
      </Button>
    {/if}
  </div>
{/snippet}

{#snippet answerAction(active: boolean)}
  <div class="mt-4 flex shrink-0 flex-wrap items-center gap-3 border-t border-border pt-4">
    <Button type="button" variant="primary" disabled={!active || !cardShown || cardLoading || !!preparedAnswer?.requested}
      class={active ? undefined : 'disabled:opacity-100'} loading={active && checkingAnswer} testId={active ? 'roam-submit-answer' : undefined} onclick={active ? submitAnswer : undefined}>
      <Check class="size-4" aria-hidden="true" />
      {$t('review.graded.submit')}
    </Button>
    {#if active && needAnswer && !cardLoading}
      <p role="status" class="text-sm text-destructive-foreground" data-testid="roam-need-answer">{$t('review.graded.need_answer')}</p>
    {/if}
  </div>
{/snippet}

{#snippet downloadButton()}
  <Button type="button" variant="outline" size="sm" disabled={!deckId || total === null || (!downloading && cardLoading)}
    testId="roam-download" label={$t(downloadLabel)}
    title={$t(downloadLabel)}
    onclick={() => void downloadDeck()}>
    {#if downloading}
      <LoaderCircle class="size-4 motion-safe:animate-spin" aria-hidden="true" />
    {:else}
      <Download class="size-4" aria-hidden="true" />
    {/if}
    <span class={focusMode ? 'hidden lg:inline' : ''}>
      {$t(downloadLabel)}
    </span>
  </Button>
{/snippet}

<svelte:window onkeydown={onWindowKey} />

<!-- The action bar owns the bottom padding so its resting edge and its sticky edge coincide. -->
<Page class="flex min-h-[calc(100dvh-var(--app-header-h,0px))] flex-col overflow-x-clip pb-0 {focusMode ? 'pt-0 sm:pt-0' : ''}">
  {#if focusMode}
    <header class="sticky top-[var(--app-titlebar-h,0px)] z-20 -mx-4 mb-4 flex items-center gap-3 border-b border-border bg-reading-stage px-4 py-2.5 sm:-mx-8 sm:px-8"
      data-testid="roam-focus-header">
      <div class="flex min-w-0 flex-1 items-center gap-2">
        <Layers class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <h1 class="truncate text-sm font-semibold text-foreground" title={selectedDeck?.name}>{selectedDeck?.name ?? $t('nav.roam')}</h1>
      </div>
      {#if retainedProgress || progressLabel}
        <p class="shrink-0 rounded-full border border-border px-2.5 py-1 text-xs font-medium text-muted-foreground tabular-nums" aria-live="polite"
          data-testid="roam-focus-progress">{retainedProgress ?? progressLabel}</p>
      {/if}
      {#if !desktop && total !== null}{@render downloadButton()}{/if}
      <Button type="button" variant="outline" size="sm" disabled={!canOpenQuestions} class={stableLoadingControl} testId="roam-questions"
        label={$t('roam.questions.open')} title={$t('roam.questions.open')} onclick={openQuestions}>
        <List class="size-4" aria-hidden="true" />
        <span class="hidden sm:inline">{$t('roam.questions.open')}</span>
      </Button>
      <Button type="button" variant="outline" size="sm" testId="roam-focus-exit" label={$t('roam.focus.exit')} title={$t('roam.focus.exit')}
        onclick={() => setFocusMode(false)}>
        <Minimize2 class="size-4" aria-hidden="true" />
        <span class="hidden sm:inline">{$t('roam.focus.exit')}</span>
      </Button>
    </header>
  {:else}
    <PageHeader title={$t('nav.roam')} description={$t('roam.hint')} testId="roam-title">
      {#snippet actions()}
        {#if !decksLoading && decks.length > 0}
          <Select
            testId="roam-deck"
            value={deckId}
            options={deckOptions}
            placeholder={$t('roam.select_deck')}
            ariaLabel={$t('roam.select_deck')}
            class="w-44"
            allowDeselect={false}
            onValueChange={(value) => {
              if (!deckId) focusMode = true;
              selectDeck(value);
            }}
          />
          <Button variant="outline" size="lg" disabled={!deckId} testId="roam-tags" onclick={() => void openTags()}>
            <Tags class="size-4" aria-hidden="true" />
            {$t('roam.tags.label')}
            {#if selectedTags.length}
              <span class="rounded-full bg-selected px-1.5 text-xs tabular-nums">{formatNumber(selectedTags.length, $localeStore)}</span>
            {/if}
          </Button>
          <Select
            testId="roam-order"
            value={order}
            options={orders}
            ariaLabel={$t('roam.order.label')}
            class="w-36"
            allowDeselect={false}
            onValueChange={selectOrder}
          />
          {#if !desktop && total !== null}{@render downloadButton()}{/if}
          {#if card}
            <Button type="button" variant="outline" size="md" disabled={!canOpenQuestions} class={stableLoadingControl} testId="roam-questions" onclick={openQuestions}>
              <List class="size-4" aria-hidden="true" />
              {$t('roam.questions.open')}
            </Button>
            <Button type="button" variant="outline" size="md" disabled={cardLoading} class={stableLoadingControl} testId="roam-focus-enter" onclick={() => setFocusMode(true)}>
              <Maximize2 class="size-4" aria-hidden="true" />
              {$t('roam.focus.enter')}
            </Button>
          {/if}
        {/if}
      {/snippet}
    </PageHeader>
  {/if}

  {#if deckFreshness}
    <div class="mb-2" role="status" data-testid="roam-deck-freshness">
      <Badge variant={deckFreshness.kind === 'latest' ? 'success' : deckFreshness.kind === 'unknown' ? 'neutral' : 'warning'}>
        {#if 'at' in deckFreshness}
          {$t(`roam.download.freshness.${deckFreshness.kind}`, { time: formatRelativeChange(deckFreshness.at, freshnessNow, $localeStore) })}
        {:else}
          {$t(`roam.download.freshness.${deckFreshness.kind}`)}
        {/if}
      </Badge>
    </div>
  {/if}
  {#if downloadState !== 'idle'}
    <p class="mb-2 text-sm text-muted-foreground" role="status" data-testid="roam-download-status">
      {$t(`roam.download.${downloadState}`, { current: formatNumber(downloadCount, $localeStore), total: formatNumber(downloadTotal, $localeStore) })}
    </p>
  {/if}

  <div class="min-w-0 flex-1 {focusMode && card ? 'flex flex-col justify-center' : ''}">
    {#if decksLoading || (cardLoading && !card)}
      <Skeleton testId="roam-loading" label={$t('common.loading')} lines={5} />
    {:else if decksFailed || cardFailed}
      <div class="space-y-3 py-16 text-center" data-testid="roam-error">
        <p role="alert" class="text-sm text-destructive-foreground">{$t('roam.failed')}</p>
        <Button type="button" variant="outline" onclick={decksFailed ? loadDecks : retryCards}>{$t('common.retry')}</Button>
      </div>
    {:else if decks.length === 0}
      <EmptyState testId="roam-no-decks" icon={Layers} text={$t('roam.no_decks')} />
    {:else if !deckId}
      <EmptyState testId="roam-pick-deck" icon={Compass} text={$t('roam.select_deck')} />
    {:else if !card}
      <EmptyState testId="roam-empty" icon={Layers} text={$t(selectedTags.length ? 'roam.empty_filtered' : 'deck.preview.empty')} />
    {/if}
    {#if frameSlots.length}
      <div bind:this={cardSurface} class:hidden={!card || decksLoading} class="relative mx-auto w-full max-w-5xl cursor-grab" data-testid={card ? 'roam-card' : undefined} aria-busy={cardLoading || !cardShown || checkingAnswer || !!preparedAnswer?.requested}>
        {#if swipe && card && !neighborFrame}
          <div class="reading-card pointer-events-none absolute inset-y-0 my-auto flex h-fit max-h-full w-full flex-col overflow-hidden p-5 sm:p-8 {swipe.armed ? 'ring-2 ring-primary/50' : ''}"
            style:left={swipe.direction === 1 ? `calc(100% + ${swipeGap}px)` : `calc(-100% - ${swipeGap}px)`}
            style:rotate="var(--roam-neighbor-tilt, 0deg)"
            data-testid="roam-neighbor" inert aria-hidden="true">
            {@render cardHeading(neighbor, false, false)}
            <div class="flex min-h-0 flex-1 flex-col justify-center-safe overflow-hidden text-sm text-muted-foreground">
              <p class="break-words line-clamp-6">{neighbor ? htmlToText(neighbor.front.html) || $t('roam.questions.no_text') : $t('common.loading')}</p>
            </div>
            {#if neighbor?.machine_graded || neighbor?.type_in}{@render answerAction(false)}{/if}
          </div>
        {/if}
        {#each frameSlots as slot (slot.key)}
          {@const framedCard = slot.card}
          {@const paired = !!framedCard && framedCard === preparedAnswer?.card}
          {@const waiting = !framedCard || framedCard !== card || (paired && slot.answer !== back)}
          {@const showingBack = slot.answer || (!waiting && back)}
          {@const framedFace = showingBack ? (framedCard === card ? checkedBack?.back ?? framedCard?.back : framedCard?.back) : framedCard?.front}
          {@const previewing = !!swipe && waiting && !slot.answer && framedCard === neighborFrame}
          <!-- Keep the keyed iframe in its own paper. Previews use the same header, centered body and answer controls as the active card. Hidden slots keep the live content width without contributing to scroll height. -->
          <div class={previewing ? `reading-card pointer-events-none absolute inset-y-0 my-auto flex h-fit max-h-full w-full flex-col overflow-hidden p-5 sm:p-8 ${swipe?.armed ? 'ring-2 ring-primary/50' : ''}` : waiting ? 'invisible absolute inset-x-0 top-0 flex h-0 flex-col overflow-clip border border-transparent px-5 sm:px-8' : 'reading-card relative flex w-full flex-col p-5 sm:p-8'}
            style:left={previewing ? (swipe?.direction === 1 ? `calc(100% + ${swipeGap}px)` : `calc(-100% - ${swipeGap}px)`) : undefined}
            style:rotate={previewing ? 'var(--roam-neighbor-tilt, 0deg)' : waiting ? undefined : 'var(--roam-active-tilt, 0deg)'}
            inert={waiting} aria-hidden={waiting ? 'true' : undefined}
            data-testid={previewing ? 'roam-swipe-frame' : !waiting ? 'roam-active-frame' : framedCard && framedCard === warmCard ? 'roam-warm-frame' : undefined}>
            {#if !waiting || previewing}
              {@render cardHeading(framedCard ?? undefined, !waiting, showingBack)}
            {/if}
            {#if !waiting && back && checkedBack?.score !== undefined}
              {@const score = checkedBack.score}
              <div class="mb-3 flex flex-wrap items-center gap-2" role="status" data-testid="roam-answer-feedback">
                <Badge variant={score >= 1 ? 'success' : score > 0 ? 'warning' : 'danger'}>
                  {$t(score >= 1 ? 'review.graded.correct' : score > 0 ? 'review.graded.partial' : 'review.graded.incorrect')}
                </Badge>
                <span class="text-xs text-muted-foreground">{$t('review.graded.score')} · {Math.round(score * 100)}%</span>
              </div>
            {/if}
            <div class="flex flex-1 flex-col justify-center-safe [&>iframe]:shrink-0 {waiting ? 'min-h-0 overflow-hidden' : swipeArrival ? '' : 'motion-safe:reading-face-arrival'}" inert={cardLoading || waiting}>
              <CardFrame
                html={framedFace?.html ?? ''}
                preloadOnly={!framedFace}
                css={readingFaceStyle(showingBack ? (framedCard === card && checkedBack ? CHECKED_BACK_CSS : REVIEW_BACK_CSS) : REVIEW_FRONT_CSS, framedFace?.css ?? '')}
                bodyClass={framedFace?.body_class ?? ''}
                side={showingBack ? 'answer' : 'question'}
                mediaBase={framedFace?.media_base ?? ''}
                autoplay={framedFace?.autoplay ?? false}
                avTags={framedFace?.av_tags ?? []}
                ordinal={framedCard?.ordinal ?? 0}
                title={$t(showingBack ? 'deck.preview.side.back' : 'deck.preview.side.front')}
                focusAnswer={false}
                roamShortcuts
                onroamdrag={(message, frame) => {
                  if (!waiting) handleDrag(message, frame);
                }}
                onkey={onFrameKey}
                onanswer={(value) => {
                  if (!waiting && !showingBack && !cardLoading && !preparedAnswer?.requested) {
                    draftAnswer = value;
                    if (hasAnswer(value)) needAnswer = false;
                  }
                }}
                onimage={(image) => {
                  if (!waiting && !cardLoading && !tagsOpen && !questionsOpen && !imagePreview) imagePreview = image;
                }}
                onshown={() => { if (framedCard) (slot.answer ? answerShown : frameShown)(framedCard); }}
              />
            </div>
            {#if (!waiting || previewing) && !showingBack && (framedCard?.machine_graded || framedCard?.type_in)}
              {@render answerAction(!waiting)}
            {/if}
            {#if !waiting && checkFailed && !cardLoading}
              <p class="mt-3 text-sm text-destructive-foreground" role="alert">{$t('roam.answer_failed')}</p>
            {/if}
            {#if !waiting && (cardLoading || !cardShown || preparedAnswer?.requested)}
              <div class="absolute bottom-2 right-2 flex items-center gap-2 rounded-full border border-border bg-reading-card px-3 py-1 text-xs text-muted-foreground shadow-sm motion-safe:skeleton-reveal" role="status" data-testid="roam-card-loading">
                <LoaderCircle class="size-4 motion-safe:animate-spin" aria-hidden="true" />
                {$t('common.loading')}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </div>

  {#if !cardFailed && (retainedProgress !== null || (total ?? 0) > 0)}
    <div class="sticky bottom-0 z-10 -mx-4 mt-6 border-t border-border bg-reading-stage px-3 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] sm:-mx-8" data-testid="roam-controls">
      {#if swipe}
        <div class="pointer-events-none absolute bottom-full left-1/2 mb-2 flex -translate-x-1/2 items-center gap-1.5 whitespace-nowrap rounded-full border px-3 py-1.5 text-xs font-medium shadow-sm {swipe.armed ? 'border-primary bg-primary text-primary-foreground' : 'border-border bg-reading-card text-muted-foreground'}"
          data-testid="roam-swipe-hint" data-armed={swipe.armed} aria-hidden="true">
          {#if swipe.direction === 1}<ChevronLeft class="size-4" />{:else}<ChevronRight class="size-4" />{/if}
          {$t(swipe.armed ? 'roam.drag.release' : 'roam.drag.continue')}
        </div>
      {/if}
      {#if !focusMode}
        <p class="mb-2 text-center text-xs text-muted-foreground tabular-nums" aria-live="polite">{retainedProgress ?? progressLabel}</p>
      {/if}
      <div class="flex flex-wrap items-center justify-center gap-2">
        <Button type="button" variant="outline" size="lg" testId="roam-prev" disabled={cardLoading || cursor === 0} class={cursor > 0 ? stableLoadingControl : undefined} onclick={() => move(-1)}>
          <ChevronLeft class="size-4" aria-hidden="true" />
          {$t('roam.previous')}
        </Button>
        <Button type="button" variant="primary" size="lg" testId="roam-flip" disabled={!card || cardLoading || checkingAnswer} class={stableLoadingControl} onclick={flipCard}>
          <RotateCw class="size-4" aria-hidden="true" />
          {$t('roam.flip')}
        </Button>
        <Button type="button" variant="outline" size="lg" testId="roam-next" disabled={cardLoading || cursor >= (total ?? 0) - 1} class={cursor < (total ?? 0) - 1 ? stableLoadingControl : undefined} onclick={() => move(1)}>
          {$t('roam.next')}
          <ChevronRight class="size-4" aria-hidden="true" />
        </Button>
      </div>
      <p class="mt-2 text-center text-xs text-muted-foreground">
        {$t(canEdit ? 'roam.shortcuts.with_edit' : 'roam.shortcuts')}
      </p>
    </div>
  {/if}
</Page>

<Dialog bind:open={tagsOpen} title={$t('deck.tag_roam.open')} description={$t('deck.tag_roam.description')} testId="roam-tags-dialog">
  {#if tagsLoading}
    <Skeleton testId="roam-tags-loading" label={$t('common.loading')} lines={3} />
  {:else if tagsFailed}
    <p role="alert" class="text-sm text-destructive-foreground">{$t('deck.tag_review.load_failed')}</p>
  {:else if deckTags.length === 0}
    <p class="text-sm text-muted-foreground">{$t('deck.tag_review.empty')}</p>
  {:else}
    <TagTree {deckId} tags={deckTags} selected={draftTags} max={maxTags} onchange={(next) => (draftTags = next)} />
  {/if}
  {#if draftTags.length >= maxTags}
    <p class="mt-3 text-xs text-muted-foreground">{$t('deck.tag_roam.limit', { count: maxTags })}</p>
  {/if}
  <div class="mt-5 flex flex-wrap items-center justify-end gap-2">
    <Button variant="ghost" disabled={draftTags.length === 0} onclick={() => (draftTags = [])} testId="roam-tags-clear">{$t('roam.tags.clear')}</Button>
    <Button variant="outline" onclick={() => (tagsOpen = false)}>{$t('common.cancel')}</Button>
    <Button onclick={applyTags} testId="roam-tags-apply">{$t('common.confirm')}</Button>
  </div>
</Dialog>

<Dialog bind:open={questionsOpen} title={$t('roam.questions.open')} description={$t('roam.questions.hint')} testId="roam-questions-dialog">
  <form class="mb-3 flex flex-wrap items-center gap-2" onsubmit={(event) => {
    event.preventDefault();
    if (validJump && jumpNumber !== undefined) jumpToQuestion(jumpNumber - 1);
  }}>
    <label class="text-sm text-muted-foreground" for="roam-question-number">{$t('deck.preview.jump.label')}</label>
    <input id="roam-question-number" type="number" min="1" max={total ?? 1} step="1"
      class="field-input w-24 tabular-nums" bind:value={jumpNumber} data-testid="roam-question-number" />
    <Button size="sm" type="submit" disabled={!validJump} testId="roam-question-jump">{$t('roam.questions.jump')}</Button>
  </form>
  {#if questionsLoading}
    <Skeleton testId="roam-questions-loading" label={$t('common.loading')} lines={5} />
  {:else if questionsFailed}
    <p role="alert" class="mb-2 text-sm text-destructive-foreground">{$t('roam.questions.failed')}</p>
    <Button size="sm" variant="outline" onclick={() => void loadQuestions(questionsPage)}>{$t('common.retry')}</Button>
  {:else}
    <ul class="max-h-72 divide-y divide-border overflow-y-auto rounded-md border border-border">
      {#each questionRows as row (row.index)}
        <li>
          <button type="button" class="flex w-full items-start gap-3 px-3 py-2 text-left text-sm hover:bg-muted focus-visible:bg-selected focus-visible:outline-none aria-[current=true]:bg-selected"
            data-testid={`roam-question-${row.index + 1}`} aria-current={row.index === cursor ? 'true' : undefined}
            onclick={() => jumpToQuestion(row.index, row.card)}>
            <span class="shrink-0 text-xs tabular-nums text-muted-foreground">{formatNumber(row.index + 1, $localeStore)}</span>
            <span class="min-w-0 break-words line-clamp-2" data-testid="roam-question-summary">{row.summary || $t('roam.questions.no_text')}</span>
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  {#if questionPageCount > 1}
    <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
      <Button size="sm" variant="outline" disabled={questionsPage === 0} testId="roam-question-prev-page" onclick={() => void loadQuestions(questionsPage - 1)}>
        <ChevronLeft class="size-4" aria-hidden="true" />{$t('notes.prev_page')}
      </Button>
      <span class="text-xs tabular-nums text-muted-foreground">
        {$t('deck.preview.position', { current: formatNumber(questionsPage + 1, $localeStore), total: formatNumber(questionPageCount, $localeStore) })}
      </span>
      <Button size="sm" variant="outline" disabled={questionsPage + 1 >= questionPageCount} testId="roam-question-next-page" onclick={() => void loadQuestions(questionsPage + 1)}>
        {$t('notes.next_page')}<ChevronRight class="size-4" aria-hidden="true" />
      </Button>
    </div>
  {/if}
</Dialog>

{#if imagePreview}
  <RoamImagePreview image={imagePreview} onClose={() => (imagePreview = null)} />
{/if}
