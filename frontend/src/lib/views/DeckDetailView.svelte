<script lang="ts">
  import { warmEditor } from '../warmEditor';
  import { onMount, onDestroy, tick } from 'svelte';
  import { get } from 'svelte/store';
  import { flip } from 'svelte/animate';
  import { navigate, replaceAddress, routeStore } from '../router';
  import { withParam, withReturn } from '../return-to';
  import { moveNotesInList, type NotePlacement } from '../note-order';
  import { localeStore, t } from '../i18n';
  import { formatIsoDay, formatMegabytes, summarizeNoteFields } from '../format';
  import { authStore, timeZoneStore } from '../auth';
  import { recallDeckList, rememberDeckList } from '../deck-list-return';
  import { apiClient, ApiClientError } from '../api';
  import type { Deck, DeckQueueCount, DeckTag, Note, BulkNotesResponse } from '../api';
  import DeckSharingView from './DeckSharingView.svelte';
  import DeckSettingsView from './DeckSettingsView.svelte';
  import Dialog from '../components/ui/Dialog.svelte';
  import TagTree from '../components/TagTree.svelte';
  import TagInput from '../components/TagInput.svelte';
  import Checkbox from '../components/ui/Checkbox.svelte';
  import Select from '../components/ui/Select.svelte';
  import Skeleton from '../components/ui/Skeleton.svelte';
  import Button from '../components/ui/Button.svelte';
  import Badge from '../components/ui/Badge.svelte';
  import Page from '../components/ui/Page.svelte';
  import PageHeader from '../components/ui/PageHeader.svelte';
  import SelectionBar from '../components/ui/SelectionBar.svelte';
  import { cn } from '../components/ui/utils';
  import { buttonVariants, listClasses, menuClasses, selectionBarButton } from '../components/ui/variants';
  import { toast } from '../components/ui/toast';
  import InlineEdit from '../components/InlineEdit.svelte';
  import ColumnResizeHandle from '../components/ui/ColumnResizeHandle.svelte';
  import PackageExportOptions from '../components/PackageExportOptions.svelte';
  import { DropdownMenu } from 'bits-ui';
  import { ChevronDown, ChevronLeft, ChevronRight, CirclePause, CirclePlay, Compass, Copy, Download, Eye, FileText, GripVertical, ArrowUp, ArrowDown, MoreHorizontal, MoveVertical, Pause, Pencil, Play, Plus, RefreshCw, Search, SearchX, Tags, Trash2, X } from '@lucide/svelte';
  import EmptyState from '../components/ui/EmptyState.svelte';

  interface Props {
    /** Test injection: when provided, nothing is fetched on mount (same convention as HomeView and other views). */
    initialDeck?: Deck | null;
    initialNotes?: Note[];
    initialTotal?: number;
    initialLoading?: boolean;
  }

  let { initialDeck = null, initialNotes = [], initialTotal = 0, initialLoading = true }: Props = $props();

  // State variables (Svelte 5 runes)
  // svelte-ignore state_referenced_locally
  let loading = $state(initialLoading);
  let error = $state<ApiClientError | Error | null>(null);
  // svelte-ignore state_referenced_locally
  let deck = $state<Deck | null>(initialDeck);
  // svelte-ignore state_referenced_locally
  let notes = $state<Note[]>(initialNotes);
  // svelte-ignore state_referenced_locally
  let total = $state(initialTotal);
  // The caller's progress through this deck; null until loaded or when the request fails, in which case the header omits it.
  let progress = $state<DeckQueueCount | null>(null);
  // Note type id → its field ids in order, for the row summaries; empty until loaded.
  let fieldOrder = $state<Record<string, string[]>>({});

  /** The list's fixed-width columns, which the header dividers resize; the content column takes the rest. */
  type ResizableColumn = 'ref' | 'tags' | 'created';
  const columnLimits: Record<ResizableColumn, { default: number; min: number; max: number }> = {
    ref: { default: 144, min: 64, max: 480 },
    tags: { default: 144, min: 64, max: 480 },
    created: { default: 104, min: 88, max: 240 },
  };
  // One width set per browser, shared by every deck: the widths follow the reader's screen, not the deck.
  const COLUMN_STORAGE_KEY = 'engram-notes-columns';

  function defaultColumnWidths(): Record<ResizableColumn, number> {
    return { ref: columnLimits.ref.default, tags: columnLimits.tags.default, created: columnLimits.created.default };
  }

  /** The stored widths, each clamped to its limits; a missing or unreadable entry keeps the default. */
  function readColumnWidths(): Record<ResizableColumn, number> {
    const widths = defaultColumnWidths();
    try {
      const stored: unknown = JSON.parse(window.localStorage.getItem(COLUMN_STORAGE_KEY) ?? '{}');
      if (typeof stored !== 'object' || stored === null) return widths;
      for (const key of Object.keys(widths) as ResizableColumn[]) {
        const value = (stored as Record<string, unknown>)[key];
        if (typeof value === 'number' && Number.isFinite(value)) {
          widths[key] = Math.min(columnLimits[key].max, Math.max(columnLimits[key].min, Math.round(value)));
        }
      }
    } catch {
      // Storage unavailable or corrupt: the defaults apply.
    }
    return widths;
  }

  function saveColumnWidths(): void {
    try {
      window.localStorage.setItem(COLUMN_STORAGE_KEY, JSON.stringify(columnWidths));
    } catch {
      // Storage unavailable: the widths last for this page only.
    }
  }

  function resetColumnWidth(key: ResizableColumn): void {
    columnWidths[key] = columnLimits[key].default;
    saveColumnWidths();
  }

  let columnWidths = $state<Record<ResizableColumn, number>>(defaultColumnWidths());
  // The external reference column appears only when a note on this page has one; most decks never set it.
  const showRefColumn = $derived(notes.some((note) => note.external_ref));
  let page = $state(1);
  let activeTab = $state<'cards' | 'sharing' | 'settings'>('cards');
  // Opened tabs stay mounted and only toggle visibility: switching back and forth does not refetch, so the loading placeholder does not flash every time.
  let visitedTabs = $state<Record<string, boolean>>({ cards: true });

  // Per-row delete state
  // The note pending delete confirmation: the confirmation lives in a dialog rather than inserting text into the row (inserting would make the row taller and squeeze the text into wrapping).
  let noteToDelete = $state<Note | null>(null);
  let deletingNoteId = $state<string | null>(null);
  let deleteError = $state('');

  // Deck deletion state: the entry point is owner-only, and a successful delete leaves the page.
  let confirmDeleteOpen = $state(false);
  let deletingDeck = $state(false);
  let deleteDeckError = $state(false);

  // Export dialog state
  let showExportModal = $state(false);
  let exporting = $state(false);
  let exportError = $state(false);
  let includeMedia = $state(true);
  let includeProgress = $state(false);
  let includeReviews = $state(false);
  let includeWeights = $state(false);
  let includeEngramMeta = $state(true);

  const perPage = 50;

  // Filter criteria: input takes effect immediately (there is no "apply" button), text input is debounced 300ms.
  // Deleted cards no longer offer a filter entry (the list only presents non-deleted content).
  // The filters and the page number live in the address as well (q, tag, page), so a reload, the
  // browser's back button and the card editor's return link all come back to the same list. They are read
  // once on mount; afterwards the page writes them back after every load.
  const initialQuery = get(routeStore).query;
  const initialPage = Math.max(1, Number.parseInt(initialQuery.page ?? '', 10) || 1);
  const scrollParam = 'return_scroll';
  let returnScroll: number | null = null;
  let returnScrollRead = false;
  let sort = $state<'created' | 'custom'>(initialQuery.sort === 'created' ? 'created' : 'custom');
  let reducedMotion = $state(false);
  let movingNote = $state(false);
  let draggingNotes = $state<string[]>([]);
  let dragPreview: HTMLElement | null = null;
  let dropMarker = $state<{ id: string; placement: NotePlacement } | null>(null);
  let destroyed = false;
  let queryInput = $state(initialQuery.q ?? '');
  let tagInput = $state(initialQuery.tag ?? '');
  // The filters of the list on screen. The inputs can run ahead of it while the debounce is pending, and an
  // address must describe the list the user sees, not the half-typed next one.
  let appliedFilters = $state({ q: '', tag: '' });
  let debounceTimer: ReturnType<typeof setTimeout> | null = null;
  // Every list load gets a generation. Filter typing, paging and the post-bulk reload can overlap, so a
  // response that lands after a newer load has started is dropped instead of overwriting that newer list.
  let listGeneration = 0;

  const studyMenuTriggerClass = cn(
    buttonVariants({ variant: 'primary', size: 'lg' }),
    'group rounded-l-none border-l border-primary-foreground/25 px-2.5 data-[state=open]:bg-primary/80',
  );
  const studyMenuItemClass = cn(menuClasses.item, 'hover:bg-menu-highlight data-[highlighted]:bg-menu-highlight');
  const maxRoamTags = 50;
  let tagMode = $state<'review' | 'roam' | 'list'>('review');
  const tagTestId = $derived(`deck-tag-${tagMode}`);
  const tagStartLabel = $derived($t(tagMode === 'roam' ? 'roam.start' : 'home.start_review'));
  const TagStartIcon = $derived(tagMode === 'roam' ? Compass : Play);

  // Both entry points share the current deck's tag choices and take the union.
  let tagReviewOpen = $state(false);
  let tagReviewLoading = $state(false);
  let tagReviewError = $state(false);
  let deckTags = $state<DeckTag[]>([]);
  let tagReviewChecked = $state<string[]>([]);

  // Use the displayed tag order so the same selection always produces the same address.
  const tagReviewHref = $derived.by(() => {
    if (tagMode === 'list') return '';
    const params = new URLSearchParams();
    params.set('deck', deckId);
    if (tagMode === 'roam' && sort === 'created') params.set('order', 'created');
    for (const item of deckTags) {
      if (tagReviewChecked.includes(item.tag)) params.append('tag', item.tag);
    }
    return params.has('tag') ? `/${tagMode}?${params}` : '';
  });

  // Refetched on every open: the note's tags may just have been bulk-edited on this page.
  async function openTagPicker(mode: 'review' | 'roam' | 'list'): Promise<void> {
    tagMode = mode;
    tagReviewOpen = true;
    tagReviewLoading = true;
    tagReviewError = false;
    tagReviewChecked = mode === 'list' && tagInput.trim() ? [tagInput.trim()] : [];
    try {
      const res = await apiClient.getDeckTags(deckId);
      deckTags = res.tags;
    } catch {
      deckTags = [];
      tagReviewError = true;
    } finally {
      tagReviewLoading = false;
    }
  }

  // Bulk actions
  let selectedIds = $state<string[]>([]);
  const targetPerPage = 12;
  let moveOpen = $state(false);
  let targetQuery = $state('');
  let targetPage = $state(1);
  let targetRows = $state<Note[]>([]);
  let targetPages = $state(1);
  let targetLoading = $state(false);
  let targetError = $state(false);
  let targetRetry = $state(0);
  let moveError = $state(false);
  let moveTarget = $state<Note | null>(null);
  let movePlacement = $state<NotePlacement>('before');
  let selectionAnchor: string | null = null;
  let selectionBase: string[] = [];
  let bulkTagInput = $state('');
  // The in-flight bulk action: only its button spins, the other buttons are disabled along with it.
  let bulkPending = $state<'delete' | 'add_tags' | 'remove_tags' | 'set_tags' | null>(null);
  const bulkBusy = $derived(bulkPending !== null);
  let bulkError = $state('');
  let confirmingBulkDelete = $state(false);
  let bulkTagsOpen = $state(false);

  const deckId = $derived($routeStore.params.id || '');

  let downloadBytes = $state<number | null>(null);
  let downloadSizeRevision = $state(0);
  $effect(() => {
    const id = deckId;
    void downloadSizeRevision;
    downloadBytes = null;
    if (!id) return;
    const request = new AbortController();
    void apiClient.getDeckDownloadSize(id, request.signal).then(({ gzip_bytes, media_bytes }) => {
      if (!request.signal.aborted && deckId === id) downloadBytes = gzip_bytes + media_bytes;
    }).catch(() => {
      // A size estimate is supplementary and must not fail the detail page.
    });
    return () => request.abort();
  });

  // This list's address, filters and page included: mirrored into the address bar, and handed to the card
  // editor as its return path.
  function deckListAddress(filters: { q: string; tag: string }, currentPage: number): string {
    const params = new URLSearchParams();
    if (filters.q) params.set('q', filters.q);
    if (filters.tag) params.set('tag', filters.tag);
    if (currentPage > 1) params.set('page', String(currentPage));
    if (sort === 'created') params.set('sort', 'created');
    const search = params.toString();
    return `${$routeStore.path}${search ? `?${search}` : ''}`;
  }
  const listAddress = $derived(deckListAddress(appliedFilters, page));
  const createHref = $derived(withReturn(`/decks/${encodeURIComponent(deckId)}/notes/new`, listAddress));

  /** The editor link of one card, returning to this list as it is now. */
  function editHref(noteId: string, from = listAddress): string {
    return withReturn(`/decks/${encodeURIComponent(deckId)}/notes/${encodeURIComponent(noteId)}/edit`, from);
  }

  function openEditor(event: MouseEvent, noteId: string): void {
    if (event.defaultPrevented || event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    navigate(editHref(noteId, rememberListReturn()));
  }

  function rememberListReturn(): string {
    const y = Math.round(window.scrollY);
    // The original history entry handles browser Back; the address handles the editor's own return link.
    window.history.replaceState({ ...window.history.state, deckScroll: { list: listAddress, y } }, '');
    const user = get(authStore).user;
    if (user && deck) {
      rememberDeckList(String(user.id), listAddress, $state.snapshot({ deck, notes, total, fieldOrder, progress }));
    }
    return withParam(listAddress, scrollParam, String(y));
  }

  function insertAdjacent(note: Note, placement: NotePlacement): void {
    const createPath = `/decks/${encodeURIComponent(deckId)}/notes/new`;
    const target = withParam(withParam(createPath, 'position_target', note.id), 'position_side', placement);
    navigate(withReturn(target, rememberListReturn()));
  }

  function restorePoint(address = listAddress): number | null {
    const fromEditor = initialQuery[scrollParam];
    if (fromEditor && /^\d+$/.test(fromEditor) && Number.isSafeInteger(Number(fromEditor))) return Number(fromEditor);
    const stored = window.history.state?.deckScroll;
    if (stored?.list === address && Number.isSafeInteger(stored.y) && stored.y >= 0) return stored.y;
    return null;
  }

  async function restoreListScroll(generation: number): Promise<void> {
    if (returnScroll === null) return;
    await tick();
    if (generation === listGeneration && returnScroll !== null) {
      window.scrollTo({ top: returnScroll, behavior: 'instant' });
      returnScroll = null;
    }
  }
  const totalPages = $derived(Math.max(1, Math.ceil(total / perPage)));
  const hasFilter = $derived(Boolean(queryInput.trim() || tagInput.trim()));
  const allSelected = $derived(notes.length > 0 && notes.every((n) => selectedIds.includes(n.id)));
  // The content-editing entries are shown according to the role the server returns: a reader can view, review, pause and configure study settings,
  // but cannot create/edit/delete cards or run bulk tag actions (the server rejects those writes anyway).
  // While deck is not loaded yet (role unknown) it renders as editable first, avoiding a needless gap in the page title area.
  const canEditContent = $derived(deck?.role !== 'reader');
  // Do not let a move target a gap hidden by a search or a pending filter request.
  const orderEditable = $derived(sort === 'custom' && canEditContent && !hasFilter && !appliedFilters.q && !appliedFilters.tag);
  const canMoveSelection = $derived(canEditContent && sort === 'custom' && selectedIds.length > 0);

  $effect(() => {
    if (!moveOpen) return;
    const requestDeck = deckId;
    const page = targetPage;
    const q = targetQuery.trim();
    // Rerun the current request when the user retries a failed search.
    void targetRetry;
    let current = true;
    targetLoading = true;
    targetError = false;
    const timer = setTimeout(async () => {
      try {
        // Search the whole deck, independently of the source page's search and tag filters.
        const result = await apiClient.getDeckNotes(requestDeck, {
          page, per_page: targetPerPage, q: q || undefined, sort: 'custom',
        });
        if (!current) return;
        targetRows = result.notes;
        targetPages = Math.max(1, Math.ceil(result.total / targetPerPage));
      } catch {
        if (current) targetError = true;
      } finally {
        if (current) targetLoading = false;
      }
    }, q ? 180 : 0);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  });

  const sortOptions = $derived([
    { value: 'created', label: $t('notes.order.created') },
    { value: 'custom', label: $t('notes.order.custom') },
  ]);
  // Only the owner can change the name and description (the same criterion on the server); other members only see the text.
  const isOwner = $derived(deck?.role === 'owner');
  const descriptionValue = $derived(deck?.description ?? '');

  /**
   * Save of the header's in-place edit: name and description go through the same endpoint, and the unchanged one is submitted along with its current value.
   * An empty name is stopped on the frontend first; 400 means an invalid name/description, 403/404 means no permission to modify. The deck name in the sidebar is synced by the change notification from the API layer (AppShell).
   */
  async function saveDeckInfo(patch: { name?: string; description?: string }): Promise<boolean> {
    if (!deck) return false;
    const name = (patch.name ?? deck.name).trim();
    const description = (patch.description ?? deck.description).trim();
    if (!name) {
      toast.error($t('deck.settings.info_error_invalid'));
      return false;
    }
    try {
      const updated = await apiClient.updateDeck(deckId, { name, description });
      deck = {
        ...deck,
        name: updated.name,
        description: updated.description,
        description_text: updated.description_text,
      };
      toast.success($t('deck.settings.info_saved'));
      return true;
    } catch (err) {
      const key =
        err instanceof ApiClientError && err.status === 400
          ? 'deck.settings.info_error_invalid'
          : err instanceof ApiClientError && (err.isForbidden || err.isNotFound)
            ? 'deck.settings.error.forbidden'
            : 'deck.settings.info_error_failed';
      toast.error($t(key));
      return false;
    }
  }

  /**
   * Delete this deck after the confirmation dialog: on success the deck no longer exists, so the page cannot stay —
   * navigate to the deck list. A failure keeps the dialog open with its error line, because closing it would look like success.
   */
  async function deleteDeck(): Promise<void> {
    if (!deck || deletingDeck) return;
    deletingDeck = true;
    deleteDeckError = false;
    try {
      await apiClient.deleteDeck(deckId);
      confirmDeleteOpen = false;
      navigate('/decks');
    } catch {
      deleteDeckError = true;
    } finally {
      deletingDeck = false;
    }
  }

  function changeListOrder(value: string): void {
    const next = value === 'created' ? 'created' : 'custom';
    if (next === sort || movingNote) return;
    sort = next;
    void loadData(1);
  }

  function removeDragPreview(): void {
    dragPreview?.remove();
    dragPreview = null;
  }

  function resetDrag(): void {
    draggingNotes = [];
    dropMarker = null;
    removeDragPreview();
  }

  function showGroupDragImage(transfer: DataTransfer, group: readonly string[]): void {
    removeDragPreview();
    const doc = window.document;
    const panel = doc.createElement('div');
    panel.className = 'pointer-events-none fixed start-0 top-0 z-[100] rounded-xl border border-border bg-popover p-2.5 text-foreground shadow-xl';
    panel.style.width = 'min(22rem, calc(100vw - 2rem))';
    panel.setAttribute('aria-hidden', 'true');
    panel.inert = true;
    panel.dataset.noteDragPreview = '';

    const heading = doc.createElement('div');
    heading.className = 'mb-1.5 px-1.5 text-xs font-semibold text-brand';
    heading.textContent = $t('notes.selected_count', { count: group.length });
    panel.append(heading);
    const selected = new Set(group);
    const cards = notes.filter((note) => selected.has(note.id));
    for (const note of cards.slice(0, 3)) {
      const item = doc.createElement('div');
      item.className = 'mb-0.5 truncate rounded-md bg-muted px-2 py-1 text-sm font-medium';
      item.textContent = noteSummary(note).primary || '—';
      panel.append(item);
    }
    if (cards.length > 3) {
      const overflow = doc.createElement('div');
      overflow.className = 'px-1.5 pt-1 text-xs text-muted-foreground';
      overflow.textContent = $t('notes.order.drag_more', { count: cards.length - 3 });
      panel.append(overflow);
    }

    // The browser captures the element after dragstart, then the page no longer needs a live preview.
    doc.body.append(panel);
    dragPreview = panel;
    transfer.setDragImage(panel, 14, 14);
    window.requestAnimationFrame(() => {
      if (dragPreview === panel) removeDragPreview();
    });
  }

  function startDrag(event: DragEvent, noteId: string): void {
    if (!orderEditable || movingNote || bulkBusy || notes.length < 2 || !event.dataTransfer) {
      event.preventDefault();
      return;
    }
    const group = notesToMove(noteId);
    const handle = event.currentTarget as HTMLElement;
    const row = handle.closest<HTMLElement>('[data-note-id]');
    event.dataTransfer.effectAllowed = 'move';
    if (group.length > 1) {
      showGroupDragImage(event.dataTransfer, group);
    } else if (row) {
      const bounds = row.getBoundingClientRect();
      event.dataTransfer.setDragImage(row, event.clientX - bounds.left, event.clientY - bounds.top);
    }
    // A plain-text payload would be inserted by the browser if dropped into a filter.
    event.dataTransfer.setData('application/x-engram-note', noteId);
    draggingNotes = group;
  }

  function placementAt(event: DragEvent): NotePlacement {
    const row = (event.currentTarget as HTMLElement).getBoundingClientRect();
    return event.clientY < row.top + row.height / 2 ? 'before' : 'after';
  }

  function dragOver(event: DragEvent, targetId: string): void {
    if (!orderEditable || movingNote || bulkBusy || !draggingNotes.length) return;
    const placement = placementAt(event);
    if (!moveNotesInList(notes, draggingNotes, targetId, placement)) {
      dropMarker = null;
      return;
    }
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    if (dropMarker?.id !== targetId || dropMarker.placement !== placement) {
      dropMarker = { id: targetId, placement };
    }
  }

  function dragLeave(event: DragEvent, targetId: string): void {
    if (dropMarker?.id !== targetId) return;
    const row = event.currentTarget as HTMLElement;
    if (!(event.relatedTarget instanceof Node && row.contains(event.relatedTarget))) dropMarker = null;
  }

  function dropNote(event: DragEvent, targetId: string): void {
    if (!orderEditable || movingNote || bulkBusy || !draggingNotes.length) return;
    event.preventDefault();
    const group = draggingNotes.slice();
    resetDrag();
    void moveOrderedNotes(group, targetId, placementAt(event));
  }

  function keyboardMove(event: KeyboardEvent, noteId: string): void {
    if (!orderEditable || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return;
    event.preventDefault();
    if (movingNote || bulkBusy) return;
    const group = notesToMove(noteId);
    const up = event.key === 'ArrowUp';
    const endpoint = up ? group[0] : group.at(-1);
    const edge = notes.findIndex((row) => row.id === endpoint);
    if (edge < 0) return;
    const neighbour = notes[edge + (up ? -1 : 1)];
    if (neighbour) void moveOrderedNotes(group, neighbour.id, up ? 'before' : 'after', noteId);
  }

  function notesToMove(id: string): string[] {
    if (!isSelected(id)) return [id];
    const selected = new Set(selectedIds);
    return notes.filter((note) => selected.has(note.id)).map((note) => note.id);
  }

  async function moveOrderedNotes(group: string[], targetId: string, placement: NotePlacement, refocus?: string): Promise<void> {
    if (!orderEditable || movingNote || bulkBusy) return;
    const previous = notes;
    const next = moveNotesInList(previous, group, targetId, placement);
    if (!next) return;

    const requestDeck = deckId;
    const requestPage = page;
    const generation = listGeneration;
    function isCurrentList(): boolean {
      return !destroyed && deckId === requestDeck && generation === listGeneration;
    }

    function restoreHandleFocus(): void {
      if (refocus && isCurrentList() && document.activeElement === document.body) {
        document.getElementById(`note-order-handle-${refocus}`)?.focus();
      }
    }

    // A filter typed and cleared before debounce should not reload the unfiltered list mid-move.
    if (debounceTimer) {
      clearTimeout(debounceTimer);
      debounceTimer = null;
    }
    notes = next;
    movingNote = true;
    if (refocus) void tick().then(restoreHandleFocus);
    try {
      await apiClient.moveDeckNotes(requestDeck, group, targetId, placement);
      if (isCurrentList()) {
        // Reconcile concurrent edits without unmounting the list or losing its selection and focus.
        try {
          const rowsAtRefresh = notes;
          const res = await apiClient.getDeckNotes(requestDeck, { page: requestPage, per_page: perPage, sort: 'custom' });
          if (isCurrentList() && notes === rowsAtRefresh) {
            notes = res.notes;
            total = res.total;
          }
        } catch {
          // The move was already saved, so keep the local order if the optional refresh fails.
        }
      }
    } catch {
      if (isCurrentList()) {
        // Revert positions only. A concurrent pause or deletion may have updated the rows.
        const positions = new Map(previous.map(({ id }, index) => [id, index]));
        notes = [...notes].sort((a, b) => (positions.get(a.id) ?? previous.length) - (positions.get(b.id) ?? previous.length));
        toast.error($t('notes.order.failed'));
      }
    } finally {
      movingNote = false;
      if (refocus) {
        await tick();
        restoreHandleFocus();
      }
    }
  }

  /**
   * Load the deck's card data and the deck metadata
   */
  async function loadData(targetPage = 1, background = false): Promise<void> {
    if (!deckId) return;
    const generation = ++listGeneration;
    resetDrag();
    loading = !background;
    error = null;
    page = targetPage;
    clearSelection();
    confirmingBulkDelete = false;

    const filters = { q: queryInput.trim(), tag: tagInput.trim() };

    try {
      if (!deck) {
        try {
          deck = await apiClient.getDeck(deckId);
        } catch {}
        if (generation !== listGeneration) return;
      }

      const params = {
        page: targetPage,
        per_page: perPage,
        q: filters.q || undefined,
        tag: filters.tag || undefined,
        ...(sort === 'custom' ? { sort: 'custom' as const } : {}),
      };
      let res = await apiClient.getDeckNotes(deckId, params);
      if (generation !== listGeneration) return;
      const lastPage = Math.max(1, Math.ceil(res.total / res.per_page));
      if (background && res.page > lastPage) {
        res = await apiClient.getDeckNotes(deckId, { ...params, page: lastPage });
        if (generation !== listGeneration) return;
      }

      notes = res.notes;
      total = res.total;
      page = res.page;
      appliedFilters = filters;
      if (!returnScrollRead) {
        returnScroll = restorePoint();
        returnScrollRead = true;
      }
      replaceAddress(listAddress);
    } catch (err) {
      if (generation !== listGeneration) return;
      // A transient refresh failure must not replace the restored list. Do not retain it after access is denied.
      if (!background || (err instanceof ApiClientError && (err.isUnauthorized || err.isForbidden || err.isNotFound))) {
        error = err instanceof Error ? err : new Error(String(err));
      }
    } finally {
      if (generation === listGeneration) {
        loading = false;
        if (!error) await restoreListScroll(generation);
      }
    }
  }

  /**
   * Load this deck's study progress. The counts endpoint answers for every visible deck at once, so this picks out the current one.
   * The numbers are supplementary: a failure leaves the header without them instead of failing the page.
   */
  async function loadProgress(): Promise<void> {
    if (!deckId) return;
    try {
      const res = await apiClient.getDeckQueueCounts();
      progress = res.decks.find((item) => item.deck_id === deckId) ?? null;
    } catch {
      progress = null;
    }
  }

  let pausing = $state(false);

  /**
   * Pause or resume this deck for the caller only. Any member may do it, so the button is not limited to the owner.
   * The progress numbers do not change, so only the deck itself is updated from the response.
   */
  async function togglePaused(): Promise<void> {
    if (!deck || pausing) return;
    const current = deck;
    pausing = true;
    try {
      const res = await apiClient.setDeckPaused(current.id, !current.paused);
      deck = { ...current, paused: res.paused };
      toast.success($t(res.paused ? 'decks.pause.done' : 'decks.resume.done', { name: current.name }));
    } catch {
      toast.error($t('decks.pause.failed'));
    } finally {
      pausing = false;
    }
  }

  /** Text input: refetch after the debounce, so not every keystroke hits the API. */
  function scheduleFilterReload(): void {
    if (debounceTimer) clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => loadData(1), 300);
  }

  function handleFilterReset(): void {
    if (debounceTimer) clearTimeout(debounceTimer);
    queryInput = '';
    tagInput = '';
    loadData(1);
  }

  function handlePrevPage(): void {
    if (page > 1) {
      loadData(page - 1);
    }
  }

  function handleNextPage(): void {
    if (page < totalPages) {
      loadData(page + 1);
    }
  }

  function isSelected(id: string): boolean {
    return selectedIds.includes(id);
  }

  function toggleSelect(id: string, checked: boolean): void {
    selectedIds = checked ? [...new Set([...selectedIds, id])] : selectedIds.filter((x) => x !== id);
    selectionAnchor = id;
    selectionBase = [...selectedIds];
  }

  function extendSelection(event: MouseEvent, id: string): void {
    if (!canEditContent || !event.shiftKey || event.button !== 0
      || event.altKey || event.ctrlKey || event.metaKey || movingNote || bulkBusy) return;
    const target = event.target;
    if (!(target instanceof Element)) return;
    const control = target.closest('a, button, input, select, textarea, [role="button"], [role="menuitem"]');
    if (control && !control.matches('[role="checkbox"], [data-note-title]')) return;
    event.preventDefault();
    // A range gesture belongs to the row, not to the checkbox or the title link underneath it.
    event.stopPropagation();
    const to = notes.findIndex((row) => row.id === id);
    const from = notes.findIndex((row) => row.id === selectionAnchor);
    if (to < 0) return;
    if (from < 0) {
      toggleSelect(id, true);
      return;
    }
    const range = notes.slice(Math.min(from, to), Math.max(from, to) + 1);
    // Repeated Shift clicks can extend or shrink the current range without losing separately checked rows.
    const visible = new Set(notes.map((row) => row.id));
    selectedIds = [...new Set([...selectionBase.filter((item) => visible.has(item)), ...range.map((row) => row.id)])];
  }

  function clearSelection(): void {
    selectedIds = [];
    selectionAnchor = null;
    selectionBase = [];
  }

  function openMove(): void {
    if (!canMoveSelection || movingNote || bulkBusy) return;
    targetQuery = '';
    targetPage = 1;
    targetRows = [];
    targetPages = 1;
    targetError = false;
    moveError = false;
    moveTarget = null;
    movePlacement = 'before';
    moveOpen = true;
  }

  async function moveToTarget(): Promise<void> {
    if (!canMoveSelection || !moveTarget || isSelected(moveTarget.id) || movingNote || bulkBusy) return;
    const requestDeck = deckId;
    const requestPage = page;
    const group = notes.filter((note) => isSelected(note.id)).map((note) => note.id);
    if (!group.length) return;
    movingNote = true;
    moveError = false;
    try {
      await apiClient.moveDeckNotes(requestDeck, group, moveTarget.id, movePlacement);
      if (destroyed || deckId !== requestDeck) return;
      moveOpen = false;
      toast.success($t('notes.move.saved'));
      await loadData(requestPage);
    } catch {
      if (destroyed || deckId !== requestDeck) return;
      if (moveOpen) moveError = true;
      else toast.error($t('notes.order.failed'));
    } finally {
      movingNote = false;
    }
  }

  function toggleSelectAll(): void {
    const next = allSelected ? [] : notes.map((n) => n.id);
    clearSelection();
    selectedIds = next;
  }

  function parseTags(raw: string): string[] {
    return raw
      .split(',')
      .map((s) => s.trim())
      .filter((s) => s !== '');
  }

  function summarizeBulk(res: BulkNotesResponse): { affected: number; notFound: number; insufficientRole: number } {
    let notFound = 0;
    let insufficientRole = 0;
    for (const item of res.skipped) {
      if (item.code === 'not_found') notFound += 1;
      else if (item.code === 'insufficient_role') insufficientRole += 1;
    }
    return { affected: res.affected, notFound, insufficientRole };
  }

  async function runBulk(action: 'delete' | 'add_tags' | 'remove_tags' | 'set_tags'): Promise<void> {
    if (bulkBusy || movingNote || selectedIds.length === 0) return;
    const tags = action === 'delete' ? [] : parseTags(bulkTagInput);
    if (action !== 'delete' && tags.length === 0) {
      bulkError = 'notes.bulk_failed';
      return;
    }
    bulkPending = action;
    bulkError = '';
    try {
      const res = await apiClient.bulkNotes({ action, note_ids: selectedIds, tags, dry_run: false });
      announceBulkResult(summarizeBulk(res));
      bulkTagInput = '';
      // The dialog closes only once the request completes: the confirm button spins while in flight, and on failure the error stays in the dialog.
      bulkTagsOpen = false;
      confirmingBulkDelete = false;
      if (action === 'delete') {
        await loadData(1);
        void loadProgress();
      } else {
        // Keep the mounted rows and scroll position while the server returns the updated tag/filter results.
        await loadData(page, true);
      }
      if (res.affected > 0) downloadSizeRevision++;
    } catch (err) {
      bulkError = err instanceof ApiClientError && err.isForbidden ? 'error.forbidden' : 'notes.bulk_failed';
    } finally {
      bulkPending = null;
    }
  }

  // Bulk results are reported with a toast: one line for how many were processed, one line per skip reason.
  function announceBulkResult(result: { affected: number; notFound: number; insufficientRole: number }): void {
    const details = [
      result.notFound > 0 ? $t('notes.bulk_skipped_not_found', { count: result.notFound }) : '',
      result.insufficientRole > 0 ? $t('notes.bulk_skipped_forbidden', { count: result.insufficientRole }) : '',
    ].filter(Boolean);
    toast.success($t('notes.bulk_result', { affected: result.affected, skipped: result.notFound + result.insufficientRole }), {
      description: details.join('；') || undefined,
    });
  }

  // Pause only affects yourself: the toggle in the list changes the caller's own pause state for all cards under this note.
  let suspendingNoteId = $state<string | null>(null);

  async function toggleSuspended(note: Note): Promise<void> {
    suspendingNoteId = note.id;
    try {
      const res = await apiClient.setNoteSuspended(note.id, !note.suspended);
      notes = notes.map((item) => (item.id === note.id ? { ...item, suspended: res.suspended } : item));
      void loadProgress();
    } catch {
      toast.error($t('notes.suspend_failed'));
    } finally {
      suspendingNoteId = null;
    }
  }

  async function deleteNote(note: Note): Promise<void> {
    deletingNoteId = note.id;
    deleteError = '';
    try {
      await apiClient.deleteNote(note.id);
      notes = notes.filter((item) => item.id !== note.id);
      selectedIds = selectedIds.filter((id) => id !== note.id);
      total = Math.max(0, total - 1);
      noteToDelete = null;
      downloadSizeRevision++;
      void loadProgress();
      toast.success($t('notes.delete_success'));
    } catch (err) {
      deleteError = err instanceof ApiClientError
        ? err.code === 'insufficient_role' ? 'error.forbidden' : err.code === 'not_found' ? 'error.not_found' : 'error.unknown'
        : 'error.unknown';
    } finally {
      deletingNoteId = null;
    }
  }

  async function exportPackage(): Promise<void> {
    exporting = true;
    exportError = false;
    try {
      const { blob, filename } = await apiClient.downloadDeckPackage(deckId, { includeMedia, includeProgress, includeReviews, includeWeights, includeEngramMeta });
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement('a');
      anchor.href = url;
      anchor.download = filename;
      anchor.click();
      anchor.remove();
      URL.revokeObjectURL(url);
      showExportModal = false;
    } catch {
      exportError = true;
    } finally {
      exporting = false;
    }
  }

  async function copyNoteId(note: Note): Promise<void> {
    try {
      await navigator.clipboard.writeText(note.id);
      toast.success($t('notes.id_copied'));
    } catch {
      toast.error($t('notes.copy_failed'));
    }
  }

  /**
   * The two-line summary of a list row: the first line is the note type's first non-empty field, the second the next
   * distinct one. Field values are HTML, so each is reduced to its text on one line — the full content is on the edit
   * page. Fields are taken in the note type's order; the field map itself is ordered by key, which would put "back"
   * before "front". A note whose type is not loaded falls back to the map's order.
   */
  function noteSummary(note: Note): { primary: string; secondary: string } {
    return summarizeNoteFields(note.fields, fieldOrder[note.note_type ?? '']);
  }

  /**
   * Loads the field order of each of the deck's note types for the row summaries. The order only refines the summary,
   * so a failure leaves the rows on the field map's order instead of failing the page.
   */
  async function loadFieldOrder(): Promise<void> {
    if (!deckId) return;
    try {
      const res = await apiClient.listNoteTypes(deckId);
      fieldOrder = Object.fromEntries((res.note_types ?? []).map((type) => [type.id, type.config.fields.map((field) => field.id)]));
    } catch {
      // Keep the map order.
    }
  }

  $effect(() => {
    if (deck && canEditContent) return warmEditor(true);
  });

  onMount(() => {
    reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (initialLoading) {
      const filters = { q: queryInput.trim(), tag: tagInput.trim() };
      const address = deckListAddress(filters, initialPage);
      const y = restorePoint(address);
      const user = get(authStore).user;
      const cached = user && y !== null ? recallDeckList(String(user.id), address) : null;
      if (cached) {
        ({ deck, notes, total, fieldOrder, progress } = cached);
        page = initialPage;
        appliedFilters = filters;
        loading = false;
        returnScroll = y;
        returnScrollRead = true;
        replaceAddress(listAddress);
        const generation = listGeneration;
        void restoreListScroll(generation).then(() => {
          if (!destroyed && generation === listGeneration) void loadData(initialPage, true);
        });
      } else {
        void loadData(initialPage);
      }
    }
    void loadProgress();
    void loadFieldOrder();
    columnWidths = readColumnWidths();
  });

  onDestroy(() => {
    destroyed = true;
    removeDragPreview();
    listGeneration++;
    if (debounceTimer) clearTimeout(debounceTimer);
  });
</script>

{#snippet columnHeader(key: ResizableColumn, label: string)}
  <!-- A resizable column's header: its label, and on its left edge the divider that resizes it. -->
  <span class="relative hidden h-full min-w-0 items-center md:flex">
    <ColumnResizeHandle
      width={columnWidths[key]}
      min={columnLimits[key].min}
      max={columnLimits[key].max}
      label={$t('notes.resize_column', { column: label })}
      testId={`notes-resize-${key}`}
      onresize={(width) => (columnWidths[key] = width)}
      oncommit={saveColumnWidths}
      onreset={() => resetColumnWidth(key)}
    />
    <span class="truncate">{label}</span>
  </span>
{/snippet}

<Page>
  <PageHeader
    title={deck ? deck.name : $t('notes.deck_title')}
    back={{ href: '/decks', label: $t('decks.list_title'), testId: 'back-to-decks' }}
  >
    {#snippet heading()}
      <h1 class="text-2xl font-semibold tracking-tight text-foreground" data-testid="deck-title">
        {#if deck}
          <InlineEdit
            value={deck.name}
            editable={isOwner}
            label={$t('deck.settings.name')}
            maxlength={200}
            testId="deck-name"
            onSave={(name) => saveDeckInfo({ name })}
          />
        {:else}
          {$t('notes.deck_title')}
        {/if}
      </h1>
      {#if deck && (deck.description || isOwner)}
        <div class="mt-1 max-w-3xl text-sm text-muted-foreground">
          <InlineEdit
            value={descriptionValue}
            editable={isOwner}
            multiline
            placeholder={$t('deck.add_description')}
            label={$t('deck.settings.description')}
            maxlength={2000}
            testId="deck-description"
            onSave={(description) => saveDeckInfo({ description })}
          />
        </div>
      {/if}
      {#if deck?.id === deckId}
        <p class="mt-2 text-[13px] tabular-nums text-muted-foreground" title={$t('decks.download_size.hint')}>
          {$t('decks.download_size.label')}:
          <span data-testid="deck-detail-download-size">
            {downloadBytes === null ? '—' : $t('decks.download_size.value', { value: formatMegabytes(downloadBytes, $localeStore) })}
          </span>
        </p>
      {/if}
      {#if deck?.paused}
        <p data-testid="deck-paused-hint" class="mt-2 flex max-w-3xl items-start gap-2 text-[13px] text-muted-foreground">
          <Badge variant="warning" class="shrink-0">{$t('decks.paused_badge')}</Badge>
          <span>{$t('deck.paused_hint')}</span>
        </p>
      {/if}
      {#if progress}
        <p data-testid="deck-progress" class="mt-2 text-[13px] tabular-nums text-muted-foreground" title={$t('decks.progress_hint')}>
          {$t('decks.progress', { studied: progress.studied_count, remaining: progress.remaining_count })}
        </p>
      {/if}
    {/snippet}
    {#snippet actions()}
      <Button variant="outline" size="lg" onclick={() => (showExportModal = true)} testId="deck-export-open">
        <Download class="size-4" aria-hidden="true" />
        <span>{$t('package.export.short')}</span>
      </Button>
      <Button
        variant="outline"
        size="lg"
        href={`/decks/${encodeURIComponent(deckId)}/preview${sort === 'custom' ? '?sort=custom' : ''}`}
        testId="deck-preview-open"
        label={$t('deck.preview.open')}
      >
        <Eye class="size-4" aria-hidden="true" />
        <span>{$t('deck.preview.open')}</span>
      </Button>
      <Button variant="outline" size="lg" href={`/decks/${encodeURIComponent(deckId)}/qa`} testId="deck-qa-open">
        <FileText class="size-4" aria-hidden="true" />
        <span>{$t('deck.qa.open')}</span>
      </Button>
      {#if canEditContent}
        <Button variant="outline" size="lg" href={createHref} testId="create-note-link">
          <Plus class="size-4" aria-hidden="true" />
          <span>{$t('notes.create')}</span>
        </Button>
      {/if}
      <div class="flex flex-wrap items-center gap-2">
        <div class="inline-flex items-stretch">
          <Button variant="primary" size="lg" class="rounded-r-none" href="/review?deck={encodeURIComponent(deckId)}" testId="deck-start-review">
            <Play class="size-4" aria-hidden="true" />
            <span>{$t('home.start_review')}</span>
          </Button>
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              class={studyMenuTriggerClass}
              aria-label={$t('deck.study.more_actions')}
              data-testid="deck-study-menu"
            >
              <ChevronDown class="size-4 transition-transform group-data-[state=open]:rotate-180 motion-reduce:transition-none" aria-hidden="true" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                class={menuClasses.content}
                align="end"
                sideOffset={4}
                onCloseAutoFocus={(event) => { if (tagReviewOpen) event.preventDefault(); }}
              >
                <DropdownMenu.Item class={studyMenuItemClass} onSelect={() => void openTagPicker('review')} data-testid="deck-tag-review-open">
                  <Tags aria-hidden="true" />
                  {$t('deck.tag_review.open')}
                </DropdownMenu.Item>
                {#if deck}
                  <DropdownMenu.Item
                    class={studyMenuItemClass}
                    onSelect={() => void togglePaused()}
                    disabled={pausing}
                    data-testid="deck-pause-toggle"
                  >
                    {#if deck.paused}<CirclePlay aria-hidden="true" />{:else}<CirclePause aria-hidden="true" />{/if}
                    {$t(deck.paused ? 'deck.resume.short' : 'deck.pause.short')}
                  </DropdownMenu.Item>
                {/if}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </div>
        <div class="inline-flex items-stretch">
          <Button
            variant="primary"
            size="lg"
            class="rounded-r-none"
            href={`/roam?deck=${encodeURIComponent(deckId)}${sort === 'created' ? '&order=created' : ''}`}
            testId="deck-roam-open"
          >
            <Compass class="size-4" aria-hidden="true" />
            <span>{$t('roam.start')}</span>
          </Button>
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              class={studyMenuTriggerClass}
              aria-label={$t('deck.roam.more_actions')}
              data-testid="deck-roam-menu"
            >
              <ChevronDown class="size-4 transition-transform group-data-[state=open]:rotate-180 motion-reduce:transition-none" aria-hidden="true" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                class={menuClasses.content}
                align="end"
                sideOffset={4}
                onCloseAutoFocus={(event) => { if (tagReviewOpen) event.preventDefault(); }}
              >
                <DropdownMenu.Item class={studyMenuItemClass} onSelect={() => void openTagPicker('roam')} data-testid="deck-tag-roam-open">
                  <Tags aria-hidden="true" />
                  {$t('deck.tag_roam.open')}
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </div>
      </div>
      {#if isOwner}
        <Button
          variant="ghost"
          size="lg"
          label={$t('decks.delete.action')}
          title={$t('decks.delete.action')}
          testId="deck-delete-open"
          onclick={() => { deleteDeckError = false; confirmDeleteOpen = true; }}
        >
          <Trash2 class="size-4" aria-hidden="true" />
        </Button>
      {/if}
    {/snippet}
  </PageHeader>

  <!-- Tabs: underline style, switching only swaps the content below, the header stays put. -->
  <div role="tablist" aria-label={deck?.name ?? ''} class="mb-6 flex gap-6 overflow-x-auto overflow-y-hidden border-b border-border">
    {#each [
      { id: 'cards', label: $t('deck.tab.notes', { count: total }), testId: 'deck-notes-tab' },
      { id: 'sharing', label: $t('deck.sharing.title'), testId: 'deck-sharing-link' },
      { id: 'settings', label: $t('deck.settings.entry'), testId: 'deck-settings-link' },
    ] as tab (tab.id)}
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === tab.id}
        data-testid={tab.testId}
        onclick={() => { activeTab = tab.id as typeof activeTab; visitedTabs[tab.id] = true; }}
        class="-mb-px whitespace-nowrap border-b-2 py-2.5 text-sm transition-colors cursor-pointer {activeTab === tab.id
          ? 'border-foreground font-medium text-foreground'
          : 'border-transparent text-muted-foreground hover:text-foreground'}"
      >
        {tab.label}
      </button>
    {/each}
  </div>

  {#if visitedTabs.sharing}
    <div hidden={activeTab !== 'sharing'}><DeckSharingView embedded /></div>
  {/if}
  {#if visitedTabs.settings}
    <!-- Study settings are each member's own, every member can open them. -->
    <div hidden={activeTab !== 'settings'}><DeckSettingsView embedded /></div>
  {/if}
  <div hidden={activeTab !== 'cards'}>
    <!-- Search and filters -->
    <form
      onsubmit={(event) => event.preventDefault()}
      class="mb-3 flex flex-wrap items-center gap-2"
      data-testid="notes-filter-form"
    >
      <label class="relative flex w-full items-center sm:w-64">
        <Search class="pointer-events-none absolute left-2.5 size-4 text-muted-foreground" aria-hidden="true" />
        <input
          type="search"
          data-testid="filter-query-input"
          disabled={movingNote}
          aria-label={$t('notes.search_placeholder')}
          placeholder={$t('notes.search_placeholder')}
          bind:value={queryInput}
          oninput={scheduleFilterReload}
          class="field-input w-full pl-8 text-sm"
        />
      </label>
      <input
        type="text"
        data-testid="filter-tag-input"
        disabled={movingNote}
        aria-label={$t('notes.tag_placeholder')}
        placeholder={$t('notes.tag_placeholder')}
        bind:value={tagInput}
        oninput={scheduleFilterReload}
        class="field-input w-full text-sm sm:w-36"
      />
      <Button type="button" variant="outline" size="lg" disabled={movingNote} testId="deck-tag-list-open" onclick={() => void openTagPicker('list')}>
        {$t('tags.pick')}
      </Button>
      <Select
        testId="notes-sort"
        value={sort}
        options={sortOptions}
        ariaLabel={$t('notes.order.label')}
        class="w-full sm:w-40"
        allowDeselect={false}
        disabled={loading || movingNote}
        onValueChange={changeListOrder}
      />
      {#if hasFilter}
        <Button variant="ghost" size="lg" testId="filter-reset-btn" onclick={handleFilterReset}>
          <X class="size-4" aria-hidden="true" />
          <span>{$t('notes.filter_reset')}</span>
        </Button>
      {/if}
    </form>

    {#if loading}
      <Skeleton testId="notes-loading" label={$t('common.loading')} lines={6} />
    {:else if error}
      <div
        data-testid={error instanceof ApiClientError && error.isUnauthorized
          ? 'notes-unauthorized'
          : error instanceof ApiClientError && error.isForbidden
            ? 'notes-forbidden'
            : error instanceof ApiClientError && error.isNotFound
              ? 'notes-not-found'
              : 'notes-failed'}
        class="space-y-3 py-16 text-center"
      >
        <p class="text-sm font-medium text-foreground">
          {#if error instanceof ApiClientError && error.isNotFound}
            {$t('notes.not_found')}
          {:else if error instanceof ApiClientError && error.isForbidden}
            {$t('notes.forbidden')}
          {:else if error instanceof ApiClientError && error.isUnauthorized}
            {$t('notes.unauthorized')}
          {:else}
            {$t('notes.failed')}
          {/if}
        </p>
        <Button testId="notes-retry" type="button" onclick={() => loadData(page)} variant="outline" size="lg">
          <RefreshCw class="size-4" aria-hidden="true" />
          <span>{$t('notes.retry')}</span>
        </Button>
      </div>
    {:else if notes.length === 0}
      <EmptyState
        testId="notes-empty"
        icon={hasFilter ? SearchX : FileText}
        text={hasFilter ? $t('notes.empty_filter') : $t('notes.empty')}
      />
    {:else}
      <!-- The column template lives in two custom properties, one per breakpoint, because the fixed columns' widths are
           user state: below md only content and actions show; from md on, the resizable columns sit between them. -->
      {@const showOrderHandles = orderEditable && notes.length > 1}
      {@const lead = showOrderHandles ? '1.75rem 2rem ' : canEditContent ? '2rem ' : ''}
      {@const cols = 'grid-cols-[var(--notes-cols-sm)] md:grid-cols-[var(--notes-cols)]'}
      {#if showOrderHandles}
        <p class="-mt-1 mb-2.5 flex min-h-6 items-center gap-1.5 text-xs text-muted-foreground"
          role="status" data-testid="notes-order-status">
          <GripVertical class="size-3.5 shrink-0" aria-hidden="true" />
          {movingNote ? $t('notes.order.saving') : selectedIds.length > 1 ? $t('notes.order.group_hint') : $t('notes.order.hint')}
        </p>
      {/if}
      <div
        data-testid="notes-list"
        class={listClasses.root}
        style:--notes-cols-sm={`${lead}minmax(0,1fr) 4.5rem`}
        style:--notes-cols={`${lead}minmax(0,1fr) ${showRefColumn ? `${columnWidths.ref}px ` : ''}${columnWidths.tags}px ${columnWidths.created}px 4.5rem`}
      >
        <div class="grid {cols} h-9 items-center gap-x-3 border-b border-border bg-surface px-4 text-xs font-medium text-muted-foreground">
          {#if showOrderHandles}<span></span>{/if}
          {#if canEditContent}
            <div class="relative grid h-full place-items-center">
              <Checkbox
                class="after:absolute after:inset-0"
                testId="bulk-select-all"
                checked={allSelected}
                indeterminate={selectedIds.length > 0 && !allSelected}
                disabled={movingNote || bulkBusy}
                onCheckedChange={toggleSelectAll}
                label={$t('notes.select_all')}
              />
            </div>
          {/if}
          <span>{$t('notes.col_content')}</span>
          {#if showRefColumn}
            {@render columnHeader('ref', $t('notes.external_ref'))}
          {/if}
          {@render columnHeader('tags', $t('notes.col_tags'))}
          {@render columnHeader('created', $t('notes.col_created'))}
          <span></span>
        </div>
        {#each notes as note (note.id)}
          {@const summary = noteSummary(note)}
          <div
            data-testid={`note-card-${note.id}`}
            data-note-id={note.id}
            data-order-source={draggingNotes.includes(note.id) ? 'true' : undefined}
            data-order-target={dropMarker?.id === note.id ? dropMarker.placement : undefined}
            role="group"
            animate:flip={{ duration: reducedMotion ? 0 : 180 }}
            onclickcapture={(event) => extendSelection(event, note.id)}
            ondragover={(event) => dragOver(event, note.id)}
            ondragleave={(event) => dragLeave(event, note.id)}
            ondrop={(event) => dropNote(event, note.id)}
            class="group relative grid {cols} min-h-14 items-center gap-x-3 border-b border-border px-4 py-2 transition-colors last:border-b-0 hover:bg-muted/50 has-[[data-state=checked]]:bg-brand-soft/60 data-[order-source=true]:opacity-45 data-[order-target]:bg-brand-soft/65"
          >
            {#if showOrderHandles}
              <button
                id={`note-order-handle-${note.id}`}
                data-testid="note-order-handle"
                type="button"
                draggable={!movingNote && !bulkBusy}
                aria-disabled={movingNote || bulkBusy}
                aria-label={$t('notes.order.handle', { name: summary.primary })}
                title={$t('notes.order.hint')}
                class="{listClasses.rowAction} inline-flex size-7 cursor-grab items-center justify-center rounded-md text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring active:cursor-grabbing aria-disabled:cursor-wait"
                ondragstart={(event) => startDrag(event, note.id)}
                ondragend={resetDrag}
                onkeydown={(event) => keyboardMove(event, note.id)}
              >
                <GripVertical class="size-4" aria-hidden="true" />
              </button>
              {#if dropMarker?.id === note.id}
                <span aria-hidden="true" class="pointer-events-none absolute inset-x-3 z-20 flex h-0.5 items-center justify-between rounded-full bg-primary {dropMarker.placement === 'before' ? 'top-0' : 'bottom-0'}">
                  <span class="size-1.5 rounded-full bg-primary"></span>
                  <span class="size-1.5 rounded-full bg-primary"></span>
                </span>
              {/if}
            {/if}
            {#if canEditContent}
              <div class="relative z-10 grid h-full min-h-9 place-items-center" data-testid="select-note-cell">
                <Checkbox
                  class="after:absolute after:inset-0"
                  testId="select-note-{note.id}"
                  checked={isSelected(note.id)}
                  disabled={movingNote || bulkBusy}
                  onCheckedChange={(checked) => toggleSelect(note.id, checked)}
                  label={$t('notes.select_one')}
                />
              </div>
            {/if}
            <div class="min-w-0" data-testid={`note-fields-${note.id}`}>
              <div class="flex min-w-0 items-center gap-2">
                {#if canEditContent}
                  <a
                    href={editHref(note.id)}
                    onclick={(event) => openEditor(event, note.id)}
                    data-note-title
                    class="min-w-0 truncate rounded-sm text-sm font-medium text-foreground hover:underline focus-visible:outline-2 focus-visible:outline-ring {note.suspended ? 'text-muted-foreground' : ''}"
                  >{summary.primary || '—'}</a>
                {:else}
                  <span class="min-w-0 truncate text-sm font-medium text-foreground">{summary.primary || '—'}</span>
                {/if}
                {#if note.suspended}
                  <Badge testId={`note-suspended-${note.id}`} class="shrink-0">
                    <Pause class="size-3" aria-hidden="true" />{$t('notes.suspended')}
                  </Badge>
                {/if}
              </div>
              {#if summary.secondary}
                <p class="truncate text-[13px] text-muted-foreground">{summary.secondary}</p>
              {/if}
            </div>
            {#if showRefColumn}
              <span
                class="hidden min-w-0 truncate font-mono text-xs text-muted-foreground md:block"
                title={note.external_ref ? `${$t('notes.external_ref')}: ${note.external_ref}` : undefined}
                data-testid={`note-ref-${note.id}`}
              >{note.external_ref ?? ''}</span>
            {/if}
            <div class="hidden min-w-0 flex-wrap gap-1 md:flex" data-testid={`note-tags-${note.id}`}>
              {#each (note.tags ?? []).slice(0, 3) as tag (tag)}
                <span class="inline-flex h-5 max-w-full items-center truncate rounded-full border border-border px-2 text-xs text-muted-foreground">{tag}</span>
              {/each}
              {#if (note.tags ?? []).length > 3}
                <span class="inline-flex h-5 items-center px-1 text-xs text-muted-foreground" title={note.tags.slice(3).join(', ')}>+{note.tags.length - 3}</span>
              {/if}
            </div>
            <span class="hidden text-[13px] tabular-nums text-muted-foreground md:block">{note.created_at ? formatIsoDay(note.created_at, $timeZoneStore) : ''}</span>
            <div class="{listClasses.rowAction} flex items-center justify-end gap-0.5">
              {#if canEditContent}
                <a
                  data-testid="edit-note-{note.id}"
                  href={editHref(note.id)}
                  onclick={(event) => openEditor(event, note.id)}
                  class="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground opacity-0 transition hover:bg-muted hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100 max-md:opacity-100"
                  aria-label={$t('note_edit.action')}
                  title={$t('note_edit.action')}
                >
                  <Pencil class="size-4" aria-hidden="true" />
                </a>
              {/if}
              <DropdownMenu.Root>
                <DropdownMenu.Trigger
                  data-testid="note-menu-{note.id}"
                  class="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground transition hover:bg-muted hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground cursor-pointer"
                  aria-label={$t('notes.more_actions')}
                  title={$t('notes.more_actions')}
                >
                  <MoreHorizontal class="size-4" aria-hidden="true" />
                </DropdownMenu.Trigger>
                <DropdownMenu.Portal>
                  <DropdownMenu.Content class={menuClasses.content} align="end" sideOffset={4}>
                    <DropdownMenu.Item
                      class={menuClasses.item}
                      data-testid="toggle-suspend-{note.id}"
                      disabled={suspendingNoteId === note.id}
                      onSelect={() => toggleSuspended(note)}
                    >
                      {#if note.suspended}<Play aria-hidden="true" />{:else}<Pause aria-hidden="true" />{/if}
                      {$t(note.suspended ? 'notes.unsuspend' : 'notes.suspend')}
                    </DropdownMenu.Item>
                    <DropdownMenu.Item class={menuClasses.item} onSelect={() => copyNoteId(note)}>
                      <Copy aria-hidden="true" />
                      {$t('notes.copy_id')}
                    </DropdownMenu.Item>
                    {#if canEditContent}
                      <DropdownMenu.Separator class={menuClasses.separator} />
                      <DropdownMenu.Item class={menuClasses.item} data-testid="insert-note-before-{note.id}" onSelect={() => insertAdjacent(note, 'before')}>
                        <ArrowUp aria-hidden="true" />
                        {$t('notes.insert_before')}
                      </DropdownMenu.Item>
                      <DropdownMenu.Item class={menuClasses.item} data-testid="insert-note-after-{note.id}" onSelect={() => insertAdjacent(note, 'after')}>
                        <ArrowDown aria-hidden="true" />
                        {$t('notes.insert_after')}
                      </DropdownMenu.Item>
                      <DropdownMenu.Separator class={menuClasses.separator} />
                      <DropdownMenu.Item
                        class={menuClasses.destructiveItem}
                        data-testid="delete-note-{note.id}"
                        onSelect={() => { noteToDelete = note; deleteError = ''; }}
                      >
                        <Trash2 aria-hidden="true" />
                        {$t('notes.delete')}…
                      </DropdownMenu.Item>
                    {/if}
                  </DropdownMenu.Content>
                </DropdownMenu.Portal>
              </DropdownMenu.Root>
            </div>
          </div>
        {/each}
      </div>

      <div class="mt-3 flex items-center justify-between text-[13px] text-muted-foreground">
        <span class="tabular-nums">{$t('notes.total_count', { total })}</span>
        {#if totalPages > 1}
          <div data-testid="notes-pagination" class="flex items-center gap-2">
            <span data-testid="notes-page-info" class="tabular-nums">{$t('notes.page_info', { page, totalPages })}</span>
            <Button testId="notes-prev-page" type="button" disabled={movingNote || page <= 1} onclick={handlePrevPage} variant="outline" size="sm">
              <ChevronLeft class="size-4" aria-hidden="true" />
              <span>{$t('notes.prev_page')}</span>
            </Button>
            <Button testId="notes-next-page" type="button" disabled={movingNote || page >= totalPages} onclick={handleNextPage} variant="outline" size="sm">
              <span>{$t('notes.next_page')}</span>
              <ChevronRight class="size-4" aria-hidden="true" />
            </Button>
          </div>
        {/if}
      </div>
    {/if}

    <!-- Bulk operations: only roles that can change content ever have a selection (readers have no checkboxes). -->
    <SelectionBar
      count={selectedIds.length}
      onClear={clearSelection}
      testId="notes-bulk-toolbar"
    >
      {#if canMoveSelection}
        <button type="button" class={selectionBarButton} disabled={bulkBusy || movingNote} onclick={openMove} data-testid="notes-move-open">
          <MoveVertical aria-hidden="true" />
          {$t('notes.move.open')}
        </button>
      {/if}
      <button type="button" class={selectionBarButton} disabled={bulkBusy || movingNote} onclick={() => { bulkError = ''; bulkTagsOpen = true; }} data-testid="bulk-tags-open">
        <Tags aria-hidden="true" />
        {$t('notes.bulk_tags')}
      </button>
      <button
        type="button"
        class={selectionBarButton}
        data-testid="bulk-delete"
        disabled={bulkBusy || movingNote}
        onclick={() => { bulkError = ''; confirmingBulkDelete = true; }}
      >
        <Trash2 aria-hidden="true" />
        {$t('notes.bulk_delete')}
      </button>
    </SelectionBar>
  </div>
</Page>

<Dialog
  bind:open={moveOpen}
  title={$t('notes.move.open')}
  description={$t('notes.move.description', { count: selectedIds.length })}
  testId="notes-move-dialog"
  size="lg"
>
  <label class="relative flex items-center">
    <Search class="pointer-events-none absolute left-2.5 size-4 text-muted-foreground" aria-hidden="true" />
    <input
      type="search"
      class="field-input w-full pl-8 text-sm"
      data-testid="notes-move-search"
      aria-label={$t('notes.move.search')}
      placeholder={$t('notes.move.search')}
      bind:value={targetQuery}
      oninput={() => (targetPage = 1)}
      disabled={movingNote}
    />
  </label>

  <div class="mt-3 h-56 overflow-y-auto rounded-md border border-border" aria-busy={targetLoading}>
    {#if targetLoading}
      <div class="p-3"><Skeleton testId="notes-move-loading" label={$t('common.loading')} lines={3} /></div>
    {:else if targetError}
      <div class="flex items-center justify-between gap-2 p-3">
        <p role="alert" class="text-sm text-destructive-foreground">{$t('notes.move.search_failed')}</p>
        <Button type="button" variant="outline" size="sm" onclick={() => (targetRetry += 1)}>{$t('common.retry')}</Button>
      </div>
    {:else if !targetRows.length}
      <p class="p-3 text-sm text-muted-foreground">{$t('notes.move.empty')}</p>
    {:else}
      {#each targetRows as candidate (candidate.id)}
        {@const summary = noteSummary(candidate)}
        <button
          type="button"
          data-testid="notes-move-target"
          aria-pressed={moveTarget?.id === candidate.id}
          disabled={isSelected(candidate.id) || movingNote}
          class="block w-full cursor-pointer border-b border-border px-3 py-2 text-left last:border-b-0 hover:bg-muted focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring aria-pressed:bg-brand-soft disabled:cursor-default disabled:opacity-55"
          onclick={() => { moveTarget = candidate; moveError = false; }}
        >
          <span class="block truncate text-sm font-medium">{summary.primary || '—'}</span>
          {#if isSelected(candidate.id)}
            <span class="block text-xs text-muted-foreground">{$t('notes.move.in_group')}</span>
          {:else if summary.secondary}
            <span class="block truncate text-xs text-muted-foreground">{summary.secondary}</span>
          {/if}
        </button>
      {/each}
    {/if}
  </div>
  {#if targetPages > 1}
    <div class="mt-2 flex items-center justify-between gap-2 text-xs text-muted-foreground">
      <Button type="button" variant="outline" size="sm" onclick={() => (targetPage -= 1)} disabled={movingNote || targetLoading || targetPage <= 1}>
        {$t('notes.prev_page')}
      </Button>
      <span>{targetPage} / {targetPages}</span>
      <Button type="button" variant="outline" size="sm" onclick={() => (targetPage += 1)} disabled={movingNote || targetLoading || targetPage >= targetPages}>
        {$t('notes.next_page')}
      </Button>
    </div>
  {/if}

  <fieldset class="mt-4 min-w-0 space-y-2" disabled={movingNote}>
    <legend class="w-full truncate text-sm font-medium">
      {moveTarget ? $t('notes.move.target', { name: noteSummary(moveTarget).primary || '—' }) : $t('notes.move.pick_target')}
    </legend>
    <div class="flex flex-wrap gap-x-5 gap-y-2 text-sm">
      <label class="inline-flex cursor-pointer items-center gap-2">
        <input type="radio" name="move-placement" class="accent-primary" bind:group={movePlacement} value="before" />
        {$t('notes.move.before')}
      </label>
      <label class="inline-flex cursor-pointer items-center gap-2">
        <input type="radio" name="move-placement" class="accent-primary" bind:group={movePlacement} value="after" />
        {$t('notes.move.after')}
      </label>
    </div>
  </fieldset>
  {#if moveError}
    <p role="alert" class="mt-3 text-sm text-destructive-foreground">{$t('notes.order.failed')}</p>
  {/if}
  <div class="mt-5 flex flex-wrap justify-end gap-2">
    <Button type="button" variant="outline" size="lg" onclick={() => (moveOpen = false)}>{$t('common.cancel')}</Button>
    <Button
      type="button"
      variant="primary"
      size="lg"
      testId="notes-move-confirm"
      disabled={!moveTarget || !canMoveSelection || movingNote}
      onclick={() => void moveToTarget()}
    >
      {$t(movingNote ? 'notes.order.saving' : 'notes.move.confirm')}
    </Button>
  </div>
</Dialog>

<!-- Tag picker for study and roaming -->
<Dialog
  bind:open={tagReviewOpen}
  title={$t(tagMode === 'list' ? 'tags.pick' : tagMode === 'roam' ? 'deck.tag_roam.open' : 'deck.tag_review.title')}
  description={$t(tagMode === 'list' ? 'tags.descendants' : tagMode === 'roam' ? 'deck.tag_roam.description' : 'deck.tag_review.description')}
  testId={`${tagTestId}-dialog`}
>
  {#if tagReviewLoading}
    <Skeleton testId={`${tagTestId}-loading`} label={$t('common.loading')} lines={3} />
  {:else if tagReviewError}
    <p role="alert" class="text-sm text-destructive-foreground" data-testid={`${tagTestId}-error`}>{$t('deck.tag_review.load_failed')}</p>
  {:else if deckTags.length === 0}
    <p class="text-sm text-muted-foreground" data-testid={`${tagTestId}-empty`}>{$t('deck.tag_review.empty')}</p>
  {:else}
    <TagTree
      {deckId}
      tags={deckTags}
      selected={tagReviewChecked}
      onchange={(next) => (tagReviewChecked = next)}
      max={tagMode === 'roam' ? maxRoamTags : undefined}
      single={tagMode === 'list'}
      testId={`${tagTestId}-list`}
    />
  {/if}
  {#if tagMode === 'review'}
    <p class="mt-3 text-xs text-muted-foreground">{$t('deck.tag_review.limit_hint')}</p>
  {:else if tagMode === 'roam' && tagReviewChecked.length >= maxRoamTags}
    <p class="mt-3 text-xs text-muted-foreground">{$t('deck.tag_roam.limit', { count: maxRoamTags })}</p>
  {/if}
  <div class="mt-5 flex flex-wrap items-center justify-end gap-2">
    <Button type="button" variant="outline" size="lg" onclick={() => (tagReviewOpen = false)}>{$t('common.cancel')}</Button>
    {#if tagMode === 'list'}
      <Button type="button" variant="primary" size="lg" testId="deck-tag-list-apply" onclick={() => {
        if (debounceTimer) clearTimeout(debounceTimer);
        tagInput = tagReviewChecked[0] ?? '';
        tagReviewOpen = false;
        void loadData(1);
      }}>{$t('common.confirm')}</Button>
    {:else if tagReviewHref}
      <Button variant="primary" size="lg" href={tagReviewHref} testId={`${tagTestId}-start`}>
        <TagStartIcon class="size-4" aria-hidden="true" />
        <span>{tagStartLabel}</span>
      </Button>
    {:else}
      <Button type="button" variant="primary" size="lg" disabled testId={`${tagTestId}-start`}>
        <TagStartIcon class="size-4" aria-hidden="true" />
        <span>{tagStartLabel}</span>
      </Button>
    {/if}
  </div>
</Dialog>

<!-- Bulk tag edit -->
<Dialog
  bind:open={bulkTagsOpen}
  title={$t('notes.bulk_tags')}
  description={$t('notes.selected_count', { count: selectedIds.length })}
  testId="notes-bulk-tags-dialog"
>
  <TagInput {deckId} bind:value={bulkTagInput} browse disabled={bulkBusy} testId="bulk-tag-input" />
  <p class="mt-1.5 text-xs text-muted-foreground">{$t('notes.bulk_tags_hint')}</p>
  {#if bulkError}
    <p role="alert" data-testid="notes-bulk-error" class="mt-3 text-sm text-destructive-foreground">{$t(bulkError)}</p>
  {/if}
  <div class="mt-5 flex flex-wrap items-center justify-end gap-2">
    <Button type="button" testId="bulk-remove-tags" loading={bulkPending === 'remove_tags'} disabled={bulkBusy || movingNote} onclick={() => runBulk('remove_tags')} variant="outline" size="lg">{$t('notes.bulk_remove_tags')}</Button>
    <Button type="button" testId="bulk-set-tags" loading={bulkPending === 'set_tags'} disabled={bulkBusy || movingNote} onclick={() => runBulk('set_tags')} variant="outline" size="lg">{$t('notes.bulk_set_tags')}</Button>
    <Button type="button" testId="bulk-add-tags" loading={bulkPending === 'add_tags'} disabled={bulkBusy || movingNote} onclick={() => runBulk('add_tags')} variant="primary" size="lg">
      {$t('notes.bulk_add_tags')}
    </Button>
  </div>
</Dialog>

<!-- Bulk delete confirmation -->
<Dialog
  bind:open={confirmingBulkDelete}
  title={$t('notes.bulk_confirm_delete')}
  description={$t('notes.bulk_delete_desc', { count: selectedIds.length })}
  testId="notes-bulk-delete-dialog"
  size="sm"
>
  {#if bulkError}
    <p role="alert" class="text-sm text-destructive-foreground">{$t(bulkError)}</p>
  {/if}
  <div class="mt-2 flex items-center justify-end gap-2">
    <Button type="button" testId="bulk-cancel-delete" variant="outline" size="lg" disabled={bulkBusy || movingNote} onclick={() => (confirmingBulkDelete = false)}>{$t('note_edit.cancel')}</Button>
    <Button type="button" testId="bulk-confirm-delete" variant="danger" size="lg" loading={bulkPending === 'delete'} disabled={bulkBusy || movingNote} onclick={() => runBulk('delete')}>
      <Trash2 class="size-4" aria-hidden="true" />
      <span>{$t('notes.bulk_delete')}</span>
    </Button>
  </div>
</Dialog>

<!-- Single-row delete confirmation -->
<Dialog
  open={noteToDelete !== null}
  onOpenChange={(open) => { if (!open && !deletingNoteId) noteToDelete = null; }}
  title={$t('notes.delete_confirm')}
  description={$t('notes.delete_desc')}
  testId="note-delete-dialog"
  size="sm"
>
  {#if deleteError}
    <p role="alert" data-testid="note-delete-error" class="text-sm text-destructive-foreground">{$t(deleteError)}</p>
  {/if}
  <div class="mt-2 flex items-center justify-end gap-2">
    <Button type="button" variant="outline" size="lg" disabled={deletingNoteId !== null} onclick={() => (noteToDelete = null)}>{$t('note_edit.cancel')}</Button>
    <Button
      type="button"
      variant="danger"
      size="lg"
      testId={noteToDelete ? `confirm-delete-note-${noteToDelete.id}` : undefined}
      loading={deletingNoteId !== null}
      onclick={() => noteToDelete && deleteNote(noteToDelete)}
    >
      <Trash2 class="size-4" aria-hidden="true" />
      <span>{$t('notes.delete')}</span>
    </Button>
  </div>
</Dialog>

<!-- Export package settings -->
<Dialog
  bind:open={showExportModal}
  title={$t('package.export.heading')}
  testId="deck-export-dialog"
>
  <PackageExportOptions bind:includeMedia bind:includeProgress bind:includeReviews bind:includeWeights bind:includeEngramMeta />

  {#if exportError}
    <p role="alert" class="mt-3 text-sm text-destructive-foreground">{$t('package.export.failed')}</p>
  {/if}

  <div class="mt-5 flex items-center justify-end gap-2">
    <Button type="button" variant="outline" size="lg" onclick={() => (showExportModal = false)}>{$t('note_edit.cancel')}</Button>
    <Button type="button" testId="deck-package-export" loading={exporting} onclick={exportPackage} variant="primary" size="lg">
      <Download class="size-4" aria-hidden="true" />
      <span>{$t('package.export.action')}</span>
    </Button>
  </div>
</Dialog>

<!-- Deck delete confirmation: deleting the deck destroys its cards, so it takes one explicit confirmation step. -->
<Dialog
  bind:open={confirmDeleteOpen}
  title={$t('decks.delete.confirm_title')}
  description={$t('decks.delete.confirm_desc', { name: deck?.name ?? '' })}
  testId="deck-detail-delete-dialog"
  size="sm"
>
  {#if deleteDeckError}
    <p role="alert" class="text-sm text-destructive-foreground" data-testid="deck-delete-error">{$t('decks.delete.failed')}</p>
  {/if}
  <div class="mt-2 flex items-center justify-end gap-2">
    <Button
      type="button"
      variant="outline"
      size="lg"
      disabled={deletingDeck}
      testId="deck-delete-cancel"
      onclick={() => (confirmDeleteOpen = false)}
    >
      {$t('decks.delete.cancel_btn')}
    </Button>
    <Button type="button" variant="danger" size="lg" loading={deletingDeck} testId="deck-delete-confirm" onclick={deleteDeck}>
      <Trash2 class="size-4" aria-hidden="true" />
      <span>{$t('decks.delete.confirm_btn')}</span>
    </Button>
  </div>
</Dialog>
