<script lang="ts">
  import Skeleton from '../components/ui/Skeleton.svelte';
  import { prepareFrames } from '../blockFrames';
  import { warmEditor } from '../warmEditor';
  import { onMount, tick, untrack } from 'svelte';
  import TagInput from '../components/TagInput.svelte';
  import { routeStore, navigate, matchRoute } from '../router';
  import { NOTE_TYPE_PARAM, RETURN_PARAM, safeReturnPath, withParam, withReturn, withoutParam } from '../return-to';
  import { t } from '../i18n';
  import { apiClient, ApiClientError } from '../api';
  import type { CreateNotesRequest, MediaItem, Note, NotePreviewCard, NoteType, NoteTypeField } from '../api';
  import NoteDeckSidebar from '../components/NoteDeckSidebar.svelte';
  import NoteFieldsForm from '../components/NoteFieldsForm.svelte';
  import MarkdownField from '../components/MarkdownField.svelte';
  import ImageOcclusionEditor from '../components/ImageOcclusionEditor.svelte';
  import ClozeAlternativesEditor from '../components/ClozeAlternativesEditor.svelte';
  import { firstImageSource } from '../image-occlusion/markup';
  import Select from '../components/ui/Select.svelte';
  import SegmentedControl from '../components/ui/SegmentedControl.svelte';
  import Button from '../components/ui/Button.svelte';
  import Checkbox from '../components/ui/Checkbox.svelte';
  import Dialog from '../components/ui/Dialog.svelte';
  import { toast } from '../components/ui/toast';
  import Page from '../components/ui/Page.svelte';
  import PageHeader from '../components/ui/PageHeader.svelte';
  import CardFrame from '../components/CardFrame.svelte';
  import { NOTE_PREVIEW_CSS, faceStyle } from '../card-frame';
  import { emptyFields, type FieldSpec } from '../card-fields';
  import { authStore } from '../auth';
  import BlockAnswer from '../components/BlockAnswer.svelte';
  import { answerRoles } from '../components/blockAnswer';
  import RichTextField, { type RichFieldOptions } from '../components/RichTextField.svelte';
  import type { MediaReference } from '../../editframe/runtime';
  import { Check, ChevronLeft, ChevronRight, Eye, PanelLeft, Pencil, Plus, RefreshCw, Trash2, X } from '@lucide/svelte';

  // One implementation covers both create and edit: whether the address carries a noteId decides the mode, and every other part of the UI is identical item by item
  // (note type, fields with their own insertion tools, tags and live preview). A successful create always leaves the editor, leaving no second "create another" path.
  //
  // The fields come from the note type the deck stores, so any type - including one that matches no stock kind - is edited
  // and previewed with its own definitions. The editor never reads the card-kind catalog and never sends a kind.
  const deckId = $derived($routeStore.params.id || '');
  const noteId = $derived($routeStore.params.noteId || '');
  const isCreate = $derived(noteId === '');

  // Where leaving the editor goes: back, cancel and a finished create all lead to the page that opened the editor when
  // it said so in the address (the review page does), and to the deck page otherwise.
  const returnTo = $derived(
    safeReturnPath($routeStore.query[RETURN_PARAM]) ?? `/decks/${encodeURIComponent(deckId)}`
  );
  const insertPosition = $derived.by<CreateNotesRequest['notes'][number]['position']>(() => {
    const { position_target: target_id, position_side: placement } = $routeStore.query;
    return isCreate && target_id && (placement === 'before' || placement === 'after') ? { target_id, placement } : undefined;
  });
  const returnMatch = $derived(matchRoute(returnTo));
  const returnPage = $derived(returnMatch.route?.path);
  const returnsToDeck = $derived(returnPage === '/decks/:id' && returnMatch.params.id === deckId);
  const listQuery = $derived(returnsToDeck ? returnMatch.query : {});
  const deckPanelPage = $derived(Math.max(1, Number.parseInt($routeStore.query.deck_panel_page ?? listQuery.page ?? '', 10) || 1));
  const deckListHref = $derived(`/decks/${encodeURIComponent(deckId)}`);
  // A link from the sidebar carries its page, so switching cards keeps the sidebar the user already opened.
  let deckPanelOpen = $state(untrack(() => !isCreate && $routeStore.query.deck_panel_page !== undefined));

  function toggleDeckPanel(): void {
    deckPanelOpen = !deckPanelOpen;
  }

  function linkDeckCard(id: string, page: number): string {
    const editor = `${deckListHref}/notes/${encodeURIComponent(id)}/edit`;
    return withReturn(withParam(editor, 'deck_panel_page', String(page)), returnTo);
  }

  // The shortcut to the note type page opens its create dialog and carries this editor's address, so the
  // note type page can send the author back here. The address drops a type handed back by an earlier
  // detour: the note type page adds the one it creates this time.
  const returnHere = $derived.by(() => {
    const search = $routeStore.search;
    return withoutParam(`${$routeStore.path}${search ? `?${search}` : ''}`, NOTE_TYPE_PARAM);
  });
  const newTypeHref = $derived(withReturn(`/decks/${encodeURIComponent(deckId)}/note-types?create=1`, returnHere));

  const RICH_PREVIEW_DEBOUNCE_MS = 500;
  // Markdown's text inputs can send many small edits; coalesce them without starving the preview during a long burst.
  const MARKDOWN_PREVIEW_DEBOUNCE_MS = 140;
  const MARKDOWN_PREVIEW_MAX_WAIT_MS = 420;

  let note = $state<Note | null>(null);
  // The deck's note types, in the order the server returns them; the selected one supplies the fields.
  let noteTypes = $state<NoteType[]>([]);
  let noteTypeId = $state('');
  // The shortcut to edit the selected type opens the note type page on that type, with the same way back.
  const editTypeHref = $derived(
    withReturn(withParam(`/decks/${encodeURIComponent(deckId)}/note-types`, NOTE_TYPE_PARAM, noteTypeId), returnHere),
  );
  let fields = $state<Record<string, unknown>>({});
  // Keep Markdown drafts separate from the canonical HTML used by the specialized field editors.
  // A format override needs to survive mode switches, even after the source is cleared to an empty string.
  type FieldWrite = string | { markdown: string } | { html: string };
  let fieldFormats = $state<Record<string, { markdown: string } | 'html'>>({});
  let editorMode = $state<'blocks' | 'rich' | 'markdown'>('blocks');
  let conversion = $state<{ field: NoteTypeField; to: 'markdown' | 'html' } | null>(null);
  let tagsText = $state('');
  // The note's origin link. It is not a field of the note type: the server keeps it in its own column.
  let sourceURL = $state('');

  let loading = $state(true);
  let saving = $state(false);
  let markdownUploads = $state(0);
  let loadError = $state(false);
  let metaError = $state(false);
  // Why the note type is unusable: the deck has none, or the edited note names one the deck no longer lists.
  let typeProblem = $state<'' | 'empty' | 'missing'>('');

  // Delete confirmation: open, in flight, and the catalog key of the last failure shown inside the dialog.
  let deleteOpen = $state(false);
  let deleting = $state(false);
  let deleteError = $state('');

  // Preview drawer below the desktop breakpoint. At lg and wider the same panel is the sticky second
  // column, so this state only decides whether it is on screen; it never adds a second HTML sink.
  const MARKDOWN_LIVE_PREVIEW_KEY = 'engram-markdown-live-preview';

  function storedMarkdownLivePreview(): boolean {
    try {
      return typeof window !== 'undefined' && window.localStorage.getItem(MARKDOWN_LIVE_PREVIEW_KEY) === '1';
    } catch {
      return false;
    }
  }

  let markdownLivePreview = $state(storedMarkdownLivePreview());
  let previewOpen = $state(false);
  let manualPreviewSignature = $state<string | null>(null);
  // The draft as it was loaded; null until the form is built. The note type shortcuts compare against it, because leaving
  // for the note type page discards whatever the author changed since.
  let baselineDraft = $state<string | null>(null);
  // The note type page address waiting for the author to confirm discarding unsaved changes; null when no confirmation is open.
  let leaveTarget = $state<string | null>(null);
  // The deck's frame media base for the rich-text fields; empty until it is fetched, or when frame media is unavailable.
  let fieldMediaBase = $state('');
  let previewTrigger = $state<HTMLButtonElement | null>(null);

  // Preview state machine: empty nothing entered yet / loading generating (the previous result may still be attached) / ready has a result /
  // incomplete fields are not complete (server 400) / error fetching failed.
  type PreviewStatus = 'empty' | 'loading' | 'ready' | 'incomplete' | 'error';
  let previewStatus = $state<PreviewStatus>('empty');
  let previewCards = $state<NotePreviewCard[] | null>(null);
  // The preview shows one card at a time: a note type with many templates or a cloze with many numbers would otherwise
  // stack every card into one long column. The index survives a re-render while typing and is clamped when the
  // number of cards shrinks, so the author keeps looking at the card they picked.
  let previewIndex = $state(0);
  const previewCount = $derived(previewCards?.length ?? 0);
  const shownIndex = $derived(Math.min(previewIndex, Math.max(previewCount - 1, 0)));
  const shownCard = $derived(previewCards?.[shownIndex] ?? null);
  const pagerButton =
    'inline-flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40';
  let previewReady = $state(false);

  // Non-reactive control slots: no state may be written after unmount; generation guarantees only the latest request can land.
  let frames = $state.raw<ReturnType<typeof prepareFrames>>();
  let disposed = false;
  let previewGeneration = 0;
  let debounceTimer: ReturnType<typeof setTimeout> | null = null;
  let markdownQueuedAt: number | null = null;

  /** The selected note type, or null while the list is still empty. */
  const selectedType = $derived(noteTypes.find((entry) => entry.id === noteTypeId) ?? null);

  /** The selected type's fields in manifest order; the form and the save payload follow this order. */
  const fieldDefs = $derived(selectedType?.config.fields ?? []);
  // A note type that declares a field called source_url edits it as that field; the separate input would write the same key.
  const typeDeclaresSource = $derived(fieldDefs.some((field) => field.id === 'source_url' || field.name === 'source_url'));

  /**
   * Whether the type is Anki's image-occlusion type. The template of the stock type carries the canvas
   * container; the name and the two mandatory fields cover a renamed or hand-made copy. The stored markup
   * alone is not enough, because during creation the occlusion field is still empty.
   */
  function isImageOcclusionType(type: NoteType | null): boolean {
    if (!type) return false;
    if (type.config.templates.some((template) => `${template.qfmt}${template.afmt}`.includes('image-occlusion-container'))) {
      return true;
    }
    if (type.name.trim().toLowerCase() === 'image occlusion') return true;
    const names = new Set(type.config.fields.map((field) => field.name));
    return names.has('Occlusion') && names.has('Image');
  }

  const occlusionType = $derived(isImageOcclusionType(selectedType));

  /**
   * The field the mask editor owns. The stock type calls it "Occlusion"; a copy that renamed it is found by
   * the markup it already stores, and the first field is the fallback for an empty hand-made type.
   */
  const occlusionField = $derived.by(() => {
    if (!occlusionType || !selectedType) return '';
    const fieldsOfType = selectedType.config.fields;
    const withMarkup = fieldsOfType.find(
      (field) => typeof fields[field.name] === 'string' && (fields[field.name] as string).includes('image-occlusion:')
    );
    if (withMarkup) return withMarkup.name;
    return (
      fieldsOfType.find((field) => /occlusion|mask/i.test(field.name))?.name ?? fieldsOfType[0]?.name ?? ''
    );
  });

  /** The named image field wins; a hand-made type falls back to its first field with an image. */
  const occlusionImageSrc = $derived.by(() => {
    if (!occlusionField) return '';
    const candidates = fieldDefs.filter((field) => field.name !== occlusionField);
    const named = candidates.find((field) => field.name === 'Image');
    for (const field of named ? [named] : candidates) {
      const html = specializedEditorHTML(field);
      // An earlier unsaved candidate can change which image wins, so do not use the previous background.
      if (html === null) return null;
      const source = firstImageSource(html);
      if (source) return source;
    }
    return '';
  });

  // The mask editor owns the occlusion field, and the cloze alternatives editor owns engram_meta as raw JSON.
  // The other fields share one form; only the fields the backend marks eligible may use the Markdown editor.
  const answerSpec = $derived(selectedType?.config.templates.length === 1 ? selectedType.config.templates[0]?.answer : null);
  const roles = $derived(answerRoles(editorMode === 'rich' ? null : answerSpec, fieldDefs, fields, fieldFormats));
  const choiceKey = $derived(roles.size && answerSpec?.control.startsWith('choice_')
    ? [...roles].find(([,role]) => role === 'answer' || role === 'answers')?.[0] : undefined);
  const specs = $derived<FieldSpec[]>(
    fieldDefs
      .filter((field) => field.name !== occlusionField && field.name !== 'engram_meta' && field.name !== choiceKey)
      .map((field) => ({ key: field.name, control: 'textarea', required: false }))
  );
  const fieldLabels = $derived(
    Object.fromEntries(
      fieldDefs
        .filter((field) => field.name !== 'engram_meta')
        .map((field) => {
          const key = 'note.fields.' + field.name;
          const localized = $t(key);
          return [field.name, field.id === field.name && localized !== key ? localized : field.name];
        })
    )
  );
  const fieldOptions = $derived(Object.fromEntries(fieldDefs.map((field) => [field.name, optionsFor(field)])));
  const fieldsByName = $derived(new Map(fieldDefs.map((field) => [field.name, field])));
  const markdownIDs = $derived(new Set(selectedType?.markdown_field_ids ?? []));
  const eligibleFields = $derived(fieldDefs.filter(
    (field) => markdownIDs.has(field.id) && field.name !== occlusionField && field.name !== 'engram_meta',
  ));
  const eligibleIDs = $derived(new Set(eligibleFields.map((field) => field.id)));
  const markdownEditing = $derived(editorMode === 'markdown' && eligibleFields.length > 0);
  const livePreview = $derived(!markdownEditing || markdownLivePreview);
  const showPreview = $derived(previewOpen);
  const faceFields = $derived(
    fieldDefs
      .filter((field) => field.name !== 'engram_meta')
      .map((field) => field.name)
  );

  const hasMetaField = $derived(fieldDefs.some((f) => f.name === 'engram_meta'));
  const clozeTemplate = $derived(
    selectedType?.config.templates.find((t) => t.answer?.control === 'cloze_blanks')
  );
  const clozeTextFieldName = $derived.by(() => {
    if (!clozeTemplate?.answer?.bindings) return '';
    const boundFieldID = clozeTemplate.answer.bindings['text'];
    if (!boundFieldID) return '';
    const field = fieldDefs.find((f) => f.id === boundFieldID || f.name === boundFieldID);
    return field?.name ?? '';
  });
  const showClozeAlternatives = $derived(hasMetaField && Boolean(clozeTextFieldName));
  const clozeField = $derived(fieldsByName.get(clozeTextFieldName));
  const clozeFormat = $derived(fieldFormat(clozeField?.id));
  const clozeSource = $derived(clozeFormat === 'html' ? undefined : clozeFormat?.markdown);
  const clozeDraftKey = $derived(JSON.stringify([noteTypeId, clozeField?.id, clozeSource]));
  let clozeDraft = $state<{ key: string; html: string } | null>(null);
  let clozeRequest = $state<{ key: string; failed: boolean } | null>(null);
  const clozeTextHTML = $derived(specializedEditorHTML(clozeField)
    ?? (clozeDraft?.key === clozeDraftKey ? clozeDraft.html : null));

  async function identifyClozeDraft(): Promise<void> {
    if (!clozeField || clozeSource === undefined) return;
    const key = clozeDraftKey;
    if (clozeRequest?.key === key && !clozeRequest.failed) return;
    clozeRequest = { key, failed: false };
    const request = clozeRequest;
    try {
      const { cloze_html } = await apiClient.previewClozeText(deckId, noteTypeId, clozeField.name, clozeSource);
      if (disposed || clozeRequest !== request) return;
      if (clozeDraftKey === key) clozeDraft = { key, html: cloze_html };
      clozeRequest = null;
    } catch {
      if (!disposed && clozeRequest === request) clozeRequest = { key, failed: true };
    }
  }

  // Note type dropdown: the list and its order come from the server, empty while the metadata is not ready.
  const typeOptions = $derived(noteTypes.map((entry) => ({ value: entry.id, label: entry.name })));

  // Stable signature of the field contents: a change to the note type or any field yields a new string, and the live preview reschedules off it.
  const signature = $derived(JSON.stringify({ type: noteTypeId, fields: collectFields() }));
  const manualPreviewStale = $derived(!livePreview && manualPreviewSignature !== null && manualPreviewSignature !== signature);

  // Draft signature: a change to the note type, the submitted fields or the tags yields a new string (tags use the parsed array, so changing only whitespace
  // does not count as a new change either). Saving is only responsible for the snapshot at the moment of submission, so it is used to tell whether the draft was already changed when the response lands.
  const draftSignature = $derived(
    JSON.stringify({ type: noteTypeId, fields: collectFields(), tags: parseTags(), source: sourceURL.trim() })
  );

  /**
   * The field's presentation options. Each one comes from the stored note type, so a field keeps the
   * behaviour its author configured instead of a form-wide default.
   */
  function optionsFor(field: NoteTypeField): RichFieldOptions {
    return {
      sticky: field.sticky,
      collapsed: field.collapsed,
      plainText: field.plain_text,
      rtl: field.rtl,
      font: field.font || undefined,
      size: field.font_size > 0 ? field.font_size : undefined,
    };
  }

  /** Blank form model for one set of fields, keyed by field name. */
  function emptyNoteFields(defs: readonly NoteTypeField[]): Record<string, unknown> {
    return emptyFields(defs.map((field) => ({ key: field.name, control: 'textarea', required: false })));
  }

  function parseTags(): string[] {
    return tagsText.split(',').map((tag) => tag.trim()).filter(Boolean);
  }

  function fieldHTML(name: string): string {
    const value = fields[name];
    return typeof value === 'string' ? value : '';
  }

  function fieldFormat(fieldID: string | undefined): { markdown: string } | 'html' | undefined {
    return fieldID !== undefined && Object.hasOwn(fieldFormats, fieldID) ? fieldFormats[fieldID] : undefined;
  }

  function savedSource(fieldID: string | undefined): string | undefined {
    if (fieldID === undefined || note?.note_type !== noteTypeId || !note?.markdown_fields || !Object.hasOwn(note.markdown_fields, fieldID)) {
      return undefined;
    }
    return note.markdown_fields[fieldID];
  }

  function savedHTML(field: NoteTypeField | undefined): string {
    if (!field || note?.note_type !== noteTypeId) return '';
    const value = note.fields[field.id] ?? note.fields[field.name];
    return typeof value === 'string' ? value : '';
  }

  // Specialized editors need the canonical HTML for the current source, not a previous draft's rendering.
  function specializedEditorHTML(field: NoteTypeField | undefined): string | null {
    if (!field) return '';
    const format = fieldFormat(field.id);
    if (!format || format === 'html') return fieldHTML(field.name);
    return format.markdown === savedSource(field.id) ? savedHTML(field) : null;
  }

  function setMarkdown(field: NoteTypeField, source: string): void {
    fieldFormats = { ...fieldFormats, [field.id]: { markdown: source } };
  }

  function confirmConversion(): void {
    const pending = conversion;
    conversion = null;
    if (!pending) return;
    const { field, to } = pending;
    if (!eligibleIDs.has(field.id)) return;
    if (to === 'markdown') {
      fields[field.name] = '';
      setMarkdown(field, '');
      return;
    }
    const format = fieldFormat(field.id);
    // The rich editor must start with HTML rendered from this exact source, not from an earlier draft.
    if (!format || format === 'html' || format.markdown !== savedSource(field.id)) return;
    fields[field.name] = savedHTML(field);
    fieldFormats = { ...fieldFormats, [field.id]: 'html' };
  }

  /**
   * Submit only fields declared by the selected type. An explicit HTML override clears the saved Markdown
   * even when the HTML is unchanged. Unedited HTML keeps the legacy shape so older notes round-trip unchanged.
   */
  function collectFields(): Record<string, FieldWrite> {
    const entries: [string, FieldWrite][] = [];
    for (const field of fieldDefs) {
      const html = fieldHTML(field.name);
      const format = eligibleIDs.has(field.id) ? fieldFormat(field.id) : undefined;
      if (format === 'html') entries.push([field.name, { html }]);
      else if (format) entries.push([field.name, { markdown: format.markdown }]);
      else if (html !== '') entries.push([field.name, html]);
    }
    return Object.fromEntries(entries);
  }

  /**
   * The fields a save submits: the form's fields plus the origin link, which the note write moves into its own column.
   * An update always sends the link, so clearing the input clears it; a create sends it only when there is one.
   */
  function submittedFields(update: boolean): Record<string, FieldWrite> {
    const out = collectFields();
    const source = sourceURL.trim();
    if (!typeDeclaresSource && (update || source !== '')) out.source_url = source;
    return out;
  }

  /**
   * Whether there is already previewable content: at least one field of the selected note type holds something.
   * An empty form sends no preview request; an incomplete one reaches the server and is reported as incomplete.
   */
  function hasContent(): boolean {
    return Object.keys(collectFields()).length > 0;
  }

  /**
   * Load one note's content into the form; the selected type comes from the note itself.
   *
   * A note response carries each field as its stored HTML string. A value of any other type is not converted: a response
   * from before this shape is left blank rather than turned into text, so saving cannot overwrite the stored HTML.
   */
  function adoptFields(loaded: Note, type: NoteType): void {
    noteTypeId = type.id;
    fields = Object.fromEntries(type.config.fields.map((field) => {
      // The response keys field values by field id; accepting the name too keeps an older payload readable.
      const value = loaded.fields[field.id] ?? loaded.fields[field.name];
      return [field.name, typeof value === 'string' ? value : ''];
    }));
    const sources = loaded.markdown_fields ?? {};
    fieldFormats = Object.fromEntries(eligibleFields.flatMap((field) => {
      const source = Object.hasOwn(sources, field.id) ? sources[field.id] : undefined;
      return typeof source === 'string' ? [[field.id, { markdown: source }]] : [];
    }));
    tagsText = loaded.tags.join(', ');
    sourceURL = loaded.source_url ?? '';
  }

  /**
   * Fetches the deck's frame media base for the rich-text fields. The fields' frames have no session cookie, so a stored
   * image shows there only through this base. A failure leaves the base empty: the fields stay editable and only their
   * images do not load.
   */
  async function loadMediaBase(): Promise<void> {
    try {
      const base = await apiClient.frameMediaBase(deckId);
      if (!disposed) fieldMediaBase = base;
    } catch {
      if (!disposed) fieldMediaBase = '';
    }
  }

  async function load(): Promise<void> {
    void loadMediaBase();
    loading = true;
    loadError = false;
    metaError = false;
    typeProblem = '';
    const noteRequest = isCreate ? null : apiClient.getNote(noteId).catch(() => null);
    // The deck's note types are the only field metadata: without them the form cannot be built.
    try {
      const response = await apiClient.listNoteTypes(deckId);
      if (disposed) return;
      noteTypes = response.note_types ?? [];
    } catch {
      if (disposed) return;
      metaError = true;
      previewReady = false;
      loading = false;
      return;
    }
    // The form is no longer initialized after unmount/a route change: late-arriving metadata must not write state or trigger the first-screen preview.
    if (disposed) return;
    try {
      if (isCreate) {
        // Creating never GETs with an empty id. The starting point is the type the note type page handed back
        // after creating it, and otherwise the first note type in the server's order. Edit mode ignores the
        // handed-back type: switching an existing note's type resets its fields, which only the author may decide.
        const requested = $routeStore.query[NOTE_TYPE_PARAM];
        const initial = noteTypes.find((entry) => entry.id === requested) ?? noteTypes[0];
        if (!initial) {
          typeProblem = 'empty';
        } else {
          noteTypeId = initial.id;
          fields = emptyNoteFields(initial.config.fields);
          previewReady = true;
        }
      } else {
        // Read the target note directly by its public id; a note that does not belong to the deck in the address is treated as "does not exist", and cross-deck editing is forbidden.
        const loaded = await noteRequest;
        if (disposed) return;
        const loadedNote = loaded && String(loaded.deck_id) === deckId ? loaded : null;
        note = loadedNote;
        if (!loadedNote) {
          loadError = true;
        } else {
          const type = noteTypes.find((entry) => entry.id === loadedNote.note_type);
          if (!type) {
            typeProblem = 'missing';
          } else {
            adoptFields(loadedNote, type);
            if (Object.keys(fieldFormats).length > 0) editorMode = 'markdown';
            previewReady = true;
          }
        }
      }
    } catch {
      if (disposed) return;
      loadError = true;
    } finally {
      if (!disposed) {
        loading = false;
        baselineDraft = draftSignature;
      }
    }
  }

  /**
   * Follows an editor shortcut. With unsaved changes the click is held and a confirmation opens instead, because the
   * note type page replaces this one and the draft would be lost without a word. A modified click (new tab) is left to
   * the browser: it keeps this page and its draft.
   */
  function followEditorLink(event: MouseEvent, href: string): void {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    if (baselineDraft === null || draftSignature === baselineDraft) return;
    event.preventDefault();
    leaveTarget = href;
  }

  /**
   * Switch note type: reinitialize the fields for the new type. Old field names do not transfer, because a name means a
   * different field (or no field) in the new type, and keeping them would only submit content the new type cannot show.
   */
  function changeNoteType(next: string): void {
    const type = noteTypes.find((entry) => entry.id === next);
    if (!type || next === noteTypeId) return;
    if (Object.values(fields).some(Boolean) || Object.keys(fieldFormats).length) {
      if (!window.confirm($t('blocks.switch'))) return;
    }
    noteTypeId = type.id;
    fields = emptyNoteFields(type.config.fields);
    fieldFormats = {};
    conversion = null;
  }

  /**
   * Uploads one file the rich-text editor's toolbar or a paste offered, and hands back the URL, the
   * deck media name and the mime type the server detected. The editor decides between an image and a
   * sound from the mime type, so a file whose name lies about its type is still inserted correctly.
   */
  async function uploadFieldMedia(file: File): Promise<MediaReference> {
    const uploaded = await apiClient.uploadDeckMedia(deckId, file);
    // The deck name is both the URL and the name: the editor's frame resolves it against the media base, and it is the
    // form a save stores, so the inserted reference shows at once and is not rewritten later.
    const name = uploaded.name ?? uploaded.sha256;
    return { url: name, name, mime: uploaded.mime };
  }

  async function uploadMarkdownImage(file: File): Promise<MediaReference> {
    markdownUploads++;
    try {
      return await uploadFieldMedia(file);
    } finally {
      markdownUploads--;
    }
  }

  /**
   * Registers one media library item's deck-scoped name for this note's deck and hands back the reference the editor
   * inserts. The response name is the canonical "<sha256>.<ext>" that a save stores, so the field refers to the picked
   * medium exactly as it would to one uploaded into the deck; the mime comes from the library's server response and
   * decides the markup (image, sound or link).
   */
  async function pickFieldMedia(item: MediaItem): Promise<MediaReference> {
    const registered = await apiClient.registerDeckMediaName(deckId, item.sha256);
    return { url: registered.name, name: registered.name, mime: item.mime };
  }

  /** The name the preview gives one card: its template, and for a cloze card also its cloze number. */
  function previewCardName(card: NotePreviewCard): string {
    return card.cloze_ordinal > 0
      ? $t('note_preview.cloze_name', { template: card.template, ordinal: card.cloze_ordinal })
      : card.template;
  }

  /** Steps the preview by one card; the buttons are disabled at both ends, so the index never wraps. */
  function stepPreview(delta: number): void {
    previewIndex = Math.min(Math.max(shownIndex + delta, 0), Math.max(previewCount - 1, 0));
  }

  /** Opens one preview surface: a column on desktop and a drawer on narrow screens. */
  function openPreview(trigger: HTMLButtonElement): void {
    previewTrigger = trigger;
    previewOpen = true;
    if (!livePreview) refreshManualPreview();
  }

  /** Return focus to the opener so closing a manual column or mobile drawer does not lose the focus position. */
  function closePreview(): void {
    if (!previewOpen) return;
    previewOpen = false;
    discardPreview();
    const trigger = previewTrigger;
    previewTrigger = null;
    if (trigger) void tick().then(() => trigger.focus());
  }

  function setMarkdownLivePreview(enabled: boolean): void {
    if (!markdownEditing || markdownLivePreview === enabled) return;
    markdownLivePreview = enabled;
    if (enabled) previewOpen = true;
    else closePreview();
    try {
      window.localStorage.setItem(MARKDOWN_LIVE_PREVIEW_KEY, enabled ? '1' : '0');
    } catch {
      // The toggle still applies to the current editor if browser storage is unavailable.
    }
  }

  function refreshManualPreview(): void {
    if (!previewReady || livePreview || !previewOpen) return;
    manualPreviewSignature = signature;
    schedulePreview(true);
  }

  function handleWindowKeydown(event: KeyboardEvent): void {
    if (event.key !== 'Escape' || event.defaultPrevented) return;
    // A confirmation dialog closes itself on Escape. Its key press must not also shut the drawer.
    if (deleteOpen || conversion) return;
    escapeEditor();
  }

  function clearPreviewTimer(): void {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer);
      debounceTimer = null;
    }
  }

  function discardPreview(): void {
    clearPreviewTimer();
    // A response from before the mode changed must not become a manual snapshot.
    previewGeneration++;
    markdownQueuedAt = null;
    previewCards = null;
    previewIndex = 0;
    previewStatus = 'empty';
    manualPreviewSignature = null;
  }

  /** Keep the previous result mounted while waiting for a replacement. */
  function schedulePreview(immediate = false): void {
    clearPreviewTimer();
    const generation = ++previewGeneration;
    if (!hasContent()) {
      markdownQueuedAt = null;
      previewStatus = 'empty';
      previewCards = null;
      return;
    }
    previewStatus = 'loading';

    const markdown = markdownEditing;
    if (immediate || (markdown && generation === 1)) {
      // An explicit request or a stored draft does not need to wait for a typing pause.
      markdownQueuedAt = null;
      void runPreview(generation);
      return;
    }

    const now = Date.now();
    markdownQueuedAt = markdown ? (markdownQueuedAt ?? now) : null;
    const delay = markdownQueuedAt === null ? RICH_PREVIEW_DEBOUNCE_MS : Math.max(0, Math.min(
      MARKDOWN_PREVIEW_DEBOUNCE_MS,
      MARKDOWN_PREVIEW_MAX_WAIT_MS - (now - markdownQueuedAt),
    ));
    debounceTimer = setTimeout(() => {
      debounceTimer = null;
      markdownQueuedAt = null;
      void runPreview(generation);
    }, delay);
  }

  /** The landing result of one preview request: a success carries the cards, whose faces carry their own media base; a failure carries the state (400 = incomplete fields, anything else = fetch failure). */
  type PreviewOutcome =
    | { ok: true; cards: NotePreviewCard[] }
    | { ok: false; status: 'incomplete' | 'error' };

  /**
   * Lands one preview result if it is still the newest generation. The faces are rendered by the frame, which typesets and
   * enhances its own document, so a stale result is simply discarded here: the newest generation is always the last one to
   * write the state, and no later round can rewrite the DOM a newer card already replaced.
   */
  function commitPreview(generation: number, outcome: PreviewOutcome): void {
    if (disposed || generation !== previewGeneration) return;
    if (!outcome.ok) {
      previewCards = null;
      previewStatus = outcome.status;
      return;
    }
    previewCards = outcome.cards;
    previewStatus = 'ready';
  }

  /** Fetch one preview. Before landing it first confirms it is still the newest generation; stale results and stale errors are both discarded. */
  async function runPreview(generation: number): Promise<void> {
    if (disposed || generation !== previewGeneration) return;
    const requestType = noteTypeId;
    const requestFields = collectFields();
    let outcome: PreviewOutcome;
    try {
      // The preview faces are rendered by the frame, so the request asks for frame-ready HTML and its media base.
      const response = await apiClient.previewNote(deckId, requestType, requestFields, { frame: true });
      if (disposed || generation !== previewGeneration) return;
      outcome = { ok: true, cards: response.cards };
    } catch (err) {
      if (disposed || generation !== previewGeneration) return;
      // 400 means "the fields are not complete yet / the note type cannot render", expressed separately from a fetch failure.
      outcome = { ok: false, status: err instanceof ApiClientError && err.status === 400 ? 'incomplete' : 'error' };
    }
    commitPreview(generation, outcome);
  }

  /** Submission entry: create and edit share one path and fork only in the landing action; duplicate submissions are ignored outright while in flight. */
  async function submit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (saving || markdownUploads > 0) return;
    if (isCreate) await create();
    else await save();
  }

  /** Edit save: update in place, keeping the card identity and the tag state, without navigating. */
  async function save(): Promise<void> {
    if (!note) return;
    // Freeze the draft at the instant of submission: the response is only responsible for this snapshot.
    const submitted = draftSignature;
    saving = true;
    try {
      const updated = await apiClient.updateNote(note.id, {
        note_type: noteTypeId,
        fields: submittedFields(true),
        tags: parseTags(),
      });
      if (disposed) return;
      // Identity lands first: even if the draft was changed while the request was in flight, later saves still point at the same card.
      note = updated;
      // A successful response makes the submitted snapshot the baseline even if there is newer local input.
      baselineDraft = submitted;
      if (draftSignature === submitted) {
        // No new input during the request: the response can safely be collected into the form and reported as saved.
        const type = noteTypes.find((entry) => entry.id === updated.note_type) ?? selectedType;
        if (type) {
          adoptFields(updated, type);
          baselineDraft = draftSignature;
        }
        dropDraft();
        toast.success($t('note_edit.saved'));
      }
      // The draft has already been changed: keep what the user is typing (do not adopt it) and do not falsely report "saved".
    } catch (err) {
      if (disposed) return;
      reportSaveError(err);
    } finally {
      if (!disposed) saving = false;
    }
  }

  /**
   * Deletes the note being edited, then leaves for the return page. The editor's own history entry is
   * replaced rather than kept: going back to it would only show a note that no longer exists.
   */
  async function deleteCurrent(): Promise<void> {
    if (!note || deleting) return;
    deleting = true;
    deleteError = '';
    try {
      await apiClient.deleteNote(note.id);
      if (disposed) return;
      dropDraft();
      deleteOpen = false;
      toast.success($t('notes.delete_success'));
      navigate(returnTo, true);
    } catch (err) {
      if (disposed) return;
      deleteError =
        err instanceof ApiClientError && err.code === 'insufficient_role'
          ? 'error.forbidden'
          : err instanceof ApiClientError && err.code === 'not_found'
            ? 'error.not_found'
            : 'error.unknown';
    } finally {
      if (!disposed) deleting = false;
    }
  }

  /** Save failure message: 400 means invalid content, so an actionable reason is given; everything else reports the generic failure. */
  function reportSaveError(err: unknown): void {
    const invalid = err instanceof ApiClientError && err.status === 400;
    if (isCreate) toast.error($t(invalid ? 'note_create.invalid' : 'note_create.failed'));
    else toast.error($t(invalid ? 'note_edit.invalid' : 'note_edit.failed'));
  }

  /** Create: it only leaves the editor once creation is confirmed successful (not dry_run, created==1, no per-row errors). */
  async function create(): Promise<void> {
    saving = true;
    try {
      const result = await apiClient.createNotes(deckId, {
        notes: [{ note_type: noteTypeId, fields: submittedFields(false), tags: parseTags(), ...(insertPosition ? { position: insertPosition } : {}) }],
      });
      // The user left while the request was in flight (route change/unmount): no more state writes, and do not pull them to the return page either.
      if (disposed) return;
      if (result.dry_run || result.created !== 1 || result.errors.length > 0) {
        if (insertPosition && result.errors.some(({ reason }) => reason === 'not_found')) {
          toast.error($t('note_create.insert_target_missing'));
        } else reportSaveError(null);
        return;
      }
      dropDraft();
      // Relative placement is visible only in custom order; cancellation still follows the original return link.
      navigate(insertPosition && returnsToDeck ? withoutParam(returnTo, 'sort') : returnTo);
    } catch (err) {
      if (disposed) return;
      reportSaveError(err);
    } finally {
      if (!disposed) saving = false;
    }
  }

  // A closed preview must not schedule renders or subscribe to typing.
  $effect(() => {
    if (!previewReady || !previewOpen) return;
    if (!livePreview) {
      untrack(() => {
        if (manualPreviewSignature === null) refreshManualPreview();
      });
      return;
    }
    const current = signature;
    void current;
    untrack(() => schedulePreview());
  });

  let fullscreen = $state(false);
  let draftEpoch = $state(0);
  let pendingDraft = $state('');
  let draftOwner = $state('');
  let wroteDraft = false;
  let storageFailed = $state(false);
  const draftKey = $derived(JSON.stringify(['engram:editor:1', $authStore.user?.id,deckId,noteId,insertPosition]));
  function dropDraft() {
    pendingDraft='';
    wroteDraft=false;
    try { if(draftOwner===draftKey) localStorage.removeItem(draftKey); } catch { storageFailed=true; }
  }
  function restoreDraft() {
    try {
      const d=JSON.parse(pendingDraft);
      if (draftSignature !== baselineDraft || !noteTypes.some(t=>t.id===d.type) || d.baseline!==baselineDraft) {
        toast.error($t('blocks.conflict')); return;
      }
      noteTypeId=d.type; fields=d.fields; fieldFormats=d.formats; tagsText=d.tags; sourceURL=d.source;
      editorMode = d.mode === 'rich' || d.mode === 'markdown' ? d.mode : 'blocks'; draftEpoch++; pendingDraft='';
    } catch { toast.error($t('blocks.conflict')); }
  }
  $effect(()=>{
    if (!baselineDraft || loading || !$authStore.user || !selectedType) return;
    // Authentication and note loading can finish in either order. Read before writing, once per account.
    if (draftOwner!==draftKey) {
      draftOwner=draftKey;
      wroteDraft=false;
      try { pendingDraft=localStorage.getItem(draftKey)??''; } catch { storageFailed=true; }
    }
    if (pendingDraft) return;
    if (draftSignature===baselineDraft) {if(wroteDraft) dropDraft();return;}
    const data=JSON.stringify({baseline:baselineDraft,type:noteTypeId,fields,formats:fieldFormats,tags:tagsText,source:sourceURL,mode:editorMode});
    const key=draftKey;
    try {localStorage.setItem(key,data);wroteDraft=true;} catch {storageFailed=true;}
  });
  function escapeEditor(){
    if (previewOpen) closePreview(); else fullscreen=false;
  }

  onMount(() => {
    void load().finally(async () => { await tick(); frames?.dispose(); });
    warmEditor(false);
    frames = prepareFrames();
    return () => {
      // Unmount/route change: stop the pending debounce and make every in-flight callback exit before writing state.
      frames?.dispose();
      disposed = true;
      clearPreviewTimer();
    };
  });
</script>

<!-- Esc closes the preview drawer. The drawer is a panel of this page rather than a dialog of its own, so its
     keyboard dismissal is handled here; a confirmation dialog handles its own Escape key. -->
<svelte:window onkeydown={handleWindowKeydown} />

<!-- The sticky action bar carries its own vertical padding, so the page's default bottom padding would
     only add an empty band under the buttons when the form is short. -->
<div class={fullscreen ? 'fixed inset-0 z-40 overflow-auto bg-background' : 'contents'}>
<Page as="section" class={deckPanelOpen ? 'max-w-[96rem] pb-0' : 'pb-0'}>
  <div class={deckPanelOpen ? 'xl:grid xl:grid-cols-[13.5rem_minmax(0,1fr)] xl:items-start xl:gap-x-6' : ''}>
  <div class={deckPanelOpen ? 'min-w-0 xl:col-start-2' : 'min-w-0'}>
  <PageHeader
    title={isCreate ? $t('note_create.title') : $t('note_edit.title')}
    back={{
      href: returnTo,
      label: $t(returnPage === '/review' ? 'note_edit.back_review' : returnPage === '/roam' ? 'note_edit.back_roam' : 'note_edit.back'),
      testId: 'note-edit-back',
    }}
  >
    {#snippet actions()}
      <Button variant="outline" size="lg" onclick={()=>fullscreen=!fullscreen}>{$t(fullscreen?'blocks.exit':'blocks.full')}</Button>
      {#if !isCreate}
        <Button
          variant="outline"
          size="lg"
          testId="note-deck-sidebar-toggle"
          ariaExpanded={deckPanelOpen}
          ariaControls={deckPanelOpen ? 'note-deck-sidebar' : undefined}
          onclick={toggleDeckPanel}
        >
          <PanelLeft class="size-4" aria-hidden="true" />
          {$t('note_edit.deck_panel.label')}
        </Button>
      {/if}
      {#if markdownEditing}
        <label class="inline-flex h-10 cursor-pointer items-center gap-2 px-2 text-sm text-muted-foreground">
          <Checkbox checked={markdownLivePreview} label={$t('note_preview.live')} testId="note-preview-live" onCheckedChange={setMarkdownLivePreview} />
          <span>{$t('note_preview.live')}</span>
        </label>
      {/if}
      <Button
        variant="outline"
        size="lg"
        testId="note-preview-toggle"
        class={showPreview ? 'lg:hidden' : ''}
        disabled={!previewReady}
        ariaExpanded={previewOpen}
        ariaControls={showPreview ? 'note-preview-panel' : undefined}
        onclick={(event) => openPreview(event.currentTarget as HTMLButtonElement)}
      >
        <Eye class="size-4" aria-hidden="true" />
        <span>{$t(livePreview ? 'note_preview.title' : 'note_preview.generate')}</span>
      </Button>
    {/snippet}
  </PageHeader>
  {#if pendingDraft}
    <div class="my-3 flex flex-wrap items-center gap-3 rounded-lg border border-border p-3 text-sm">
      {$t('blocks.draft')}
      <Button size="sm" onclick={restoreDraft}>{$t('blocks.restore')}</Button>
      <Button size="sm" variant="outline" onclick={dropDraft}>{$t('blocks.discard')}</Button>
    </div>
  {/if}
  {#if storageFailed}<p class="text-sm text-destructive">{$t('blocks.storage')}</p>{/if}
  </div>
  {#if deckPanelOpen}
    <NoteDeckSidebar
      {deckId}
      {noteId}
      {noteTypes}
      initialPage={deckPanelPage}
      query={listQuery.q ?? ''}
      tag={listQuery.tag ?? ''}
      sort={listQuery.sort === 'created' ? 'created' : 'custom'}
      returnHref={returnsToDeck ? returnTo : deckListHref}
      linkFor={linkDeckCard}
      onfollow={followEditorLink}
    />
  {/if}
  <div class={deckPanelOpen ? 'min-w-0 xl:col-start-2' : 'min-w-0'}>
  {#if loading}
    <Skeleton testId="note-edit-loading" label={$t('note_edit.loading')} lines={6} />
  {:else if !isCreate && loadError && !note}
    <p role="alert" data-testid="note-edit-not-found" class="text-sm text-destructive-foreground">{$t('note_edit.not_found')}</p>
  {:else if metaError}
    <p role="alert" data-testid="note-edit-metadata-error" class="text-sm text-destructive-foreground">{$t('common.error')}</p>
  {:else if typeProblem === 'empty'}
    <p role="alert" data-testid="note-edit-no-types" class="text-sm text-muted-foreground">{$t('note_edit.type.empty')}</p>
    <Button variant="outline" size="lg" class="mt-4" href={newTypeHref} testId="note-edit-new-type">
      <Plus class="size-4" aria-hidden="true" />
      <span>{$t('note_edit.type.create')}</span>
    </Button>
  {:else if typeProblem === 'missing'}
    <p role="alert" data-testid="note-edit-type-missing" class="text-sm text-destructive-foreground">{$t('note_edit.type.missing')}</p>
  {:else}
    <form onsubmit={submit} data-testid="note-editor-form">
      <div class="grid gap-8 lg:items-start {showPreview ? 'lg:grid-cols-2' : ''}">
        <!-- Left column: input. Note type, its fields (every field carries its own formatting and insertion tools)
             and the tags; the tools sit on the field they write into, so nothing has to be scrolled to on a phone. -->
        <div class="min-w-0 space-y-8">
          <div class="space-y-5">
            <!-- With a single note type there is nothing to choose, so the selector would only take space and
                 the row names the type instead. The shortcut to create a type is on the row either way. -->
            <div>
              <div class="flex items-center justify-between gap-3">
                {#if noteTypes.length > 1}
                  <span class="block text-sm font-medium text-foreground">{$t('note_edit.type.label')}</span>
                {:else}
                  <span class="min-w-0 truncate text-sm text-muted-foreground" data-testid="note-edit-type-name">
                    {$t('note_edit.type.current', { name: selectedType?.name ?? '' })}
                  </span>
                {/if}
                <div class="-mr-2 flex shrink-0 items-center gap-1">
                  {#if noteTypeId}
                    <Button
                      variant="ghost"
                      size="xs"
                      href={editTypeHref}
                      testId="note-edit-edit-type"
                      onclick={(event) => followEditorLink(event, editTypeHref)}
                    >
                      <Pencil class="size-3.5" aria-hidden="true" />
                      <span>{$t('note_edit.type.edit')}</span>
                    </Button>
                  {/if}
                  <Button
                    variant="ghost"
                    size="xs"
                    href={newTypeHref}
                    testId="note-edit-new-type"
                    onclick={(event) => followEditorLink(event, newTypeHref)}
                  >
                    <Plus class="size-3.5" aria-hidden="true" />
                    <span>{$t('note_edit.type.create')}</span>
                  </Button>
                </div>
              </div>
              {#if noteTypes.length > 1}
                <Select
                  class="mt-1.5 w-full"
                  testId="note-edit-type"
                  value={noteTypeId}
                  onValueChange={changeNoteType}
                  options={typeOptions}
                />
                <p class="mt-1.5 text-xs text-muted-foreground">{$t('note_edit.type.hint')}</p>
              {/if}
            </div>

            {#if fieldDefs.length > 0}
              <SegmentedControl
                value={editorMode}
                options={[
                  { value: 'blocks', label: $t('blocks.mode') },
                  ...(eligibleFields.length ? [{ value: 'markdown', label: $t('note_edit.mode.markdown') }] : []),
                  { value: 'rich', label: $t('blocks.legacy') },
                ]}
                onValueChange={(next) => {
                  if (next === 'markdown' && !markdownLivePreview) closePreview();
                  editorMode = next === 'markdown' ? 'markdown' : next === 'rich' ? 'rich' : 'blocks';
                }}
                ariaLabel={$t('note_edit.mode.label')}
                itemTestIdPrefix="note-editor-mode-"
              />
            {/if}

            <NoteFieldsForm
              {specs}
              {fields}
              {faceFields}
              {fieldOptions}
              labels={fieldLabels}
              testIdPrefix="note-field"
              upload={uploadFieldMedia}
              pickMedia={pickFieldMedia}
              mediaDeckId={deckId}
              mediaBase={fieldMediaBase}
            >
              {#snippet faceEditor(key, label, richEditor)}
                {@const field = fieldsByName.get(key)!}
                {@const html = fieldHTML(key)}
                {@const format = fieldFormat(field.id)}
                {@const source = format === 'html' ? undefined : format?.markdown}
                {@const eligible = eligibleIDs.has(field.id)}
                {@const markdownMode = eligible && editorMode === 'markdown'}
                {#if markdownMode && (source !== undefined || html === '')}
                  {#key noteTypeId}
                    <MarkdownField
                      testId="note-field-{key}-markdown"
                      {label}
                      rtl={field.rtl}
                      value={source ?? ''}
                      onvalue={(value) => setMarkdown(field, value)}
                      upload={uploadMarkdownImage}
                    />
                  {/key}
                {:else if eligible && source !== undefined}
                  {@const needsSave = source !== savedSource(field.id)}
                  <div class="mt-1.5 rounded-md border border-border px-3 py-2">
                    <p class="text-sm text-muted-foreground">
                      {$t(needsSave ? (isCreate ? 'note_edit.mode.create_first' : 'note_edit.mode.save_first') : 'note_edit.mode.source_protected')}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      class="mt-2"
                      testId="note-field-{key}-convert-html"
                      disabled={needsSave || saving}
                      onclick={() => (conversion = { field, to: 'html' })}
                    >{$t('note_edit.mode.convert_html')}</Button>
                  </div>
                {:else}
                  {#if roles.has(key) && !markdownMode}
                    {#key noteTypeId + ':' + draftEpoch}
                      <BlockAnswer role={roles.get(key)!} {label} value={html} answer={choiceKey ? fieldHTML(choiceKey) : ''}
                        multi={answerSpec?.control === 'choice_multi'}
                        onchange={(value, answer) => { fields[key]=value; if(choiceKey && answer !== undefined) fields[choiceKey]=answer; }} />
                    {/key}
                  {:else if editorMode === 'blocks' && !field.plain_text}
                    {#key noteTypeId + ':' + draftEpoch + ':' + editorMode}
                      <RichTextField blocks {frames} cloze={key===clozeTextFieldName} {label} value={html} testId="note-field-{key}"
                        options={fieldOptions[key]} upload={uploadMarkdownImage} mediaBase={fieldMediaBase}
                        mediaDeckId={deckId} pickMedia={pickFieldMedia} onvalue={v=>fields[key]=v} onescape={escapeEditor}/>
                    {/key}
                  {:else}
                    {@render richEditor()}
                  {/if}
                  {#if markdownMode}
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      class="mt-2"
                      testId="note-field-{key}-replace-markdown"
                      onclick={() => (conversion = { field, to: 'markdown' })}
                    >{$t('note_edit.mode.replace_markdown')}</Button>
                  {/if}
                {/if}
              {/snippet}
            </NoteFieldsForm>

            {#if occlusionField}
              {#if occlusionImageSrc === null}
                <p class="text-sm text-muted-foreground" data-testid="occlusion-save-first">
                  {$t(isCreate ? 'note_edit.mode.occlusion_create_first' : 'note_edit.mode.occlusion_save_first')}
                </p>
              {:else}
                <ImageOcclusionEditor
                  value={fieldHTML(occlusionField)}
                  imageSrc={occlusionImageSrc}
                  onchange={(next) => {
                    fields[occlusionField] = next;
                  }}
                />
              {/if}
            {/if}

            {#if showClozeAlternatives && clozeTextFieldName}
              {#if clozeTextHTML === null}
                <div class="flex flex-wrap items-center gap-2">
                  <Button type="button" variant="outline" size="sm" testId="cloze-identify-draft"
                    loading={clozeRequest?.key === clozeDraftKey && !clozeRequest.failed}
                    onclick={() => void identifyClozeDraft()}>{$t('note_edit.cloze_alternatives.identify')}</Button>
                  {#if clozeRequest?.key === clozeDraftKey && clozeRequest.failed}
                    <p role="alert" class="text-sm text-destructive-foreground">{$t('note_edit.cloze_alternatives.identify_failed')}</p>
                  {/if}
                </div>
              {:else}
                <ClozeAlternativesEditor
                  textFieldValue={clozeTextHTML}
                  metaValue={fieldHTML('engram_meta')}
                  onchange={(next) => {
                    fields['engram_meta'] = next;
                  }}
                />
              {/if}
            {/if}

            <TagInput {deckId} bind:value={tagsText} />

            {#if !typeDeclaresSource}
              <label class="block text-sm font-medium text-foreground">{$t('note.fields.source_url')}
                <input
                  data-testid="note-source-url"
                  type="text"
                  inputmode="url"
                  autocomplete="off"
                  spellcheck="false"
                  placeholder="https://"
                  bind:value={sourceURL}
                  class="field-input text-sm mt-1.5 w-full"
                />
              </label>
            {/if}
          </div>
        </div>

        {#if showPreview}
          <!-- Manual mode leaves the whole width to editing until the author asks for a preview. Both breakpoints
               use this same panel so a resize never creates a second set of card frames. -->
          <div class={previewOpen ? 'min-w-0 lg:sticky lg:top-6' : 'hidden min-w-0 lg:sticky lg:top-6 lg:block'}>
            {#if previewOpen}
              <!-- Below lg only: the drawer covers the form, and this closes it. Escape is handled by the window handler. -->
              <div
                class="fixed inset-0 z-30 bg-overlay backdrop-blur-[2px] lg:hidden"
                data-testid="note-preview-backdrop"
                aria-hidden="true"
                onclick={() => closePreview()}
              ></div>
            {/if}
            <div
              id="note-preview-panel"
              data-testid="note-preview-panel"
              data-open={previewOpen ? 'true' : undefined}
              role="region"
              aria-labelledby="note-preview-heading"
              class={previewOpen
                ? 'fixed inset-x-0 bottom-0 z-40 flex max-h-[85vh] flex-col overflow-hidden rounded-t-xl border-t border-border bg-surface shadow-2xl max-lg:animate-in max-lg:fade-in-0 max-lg:slide-in-from-bottom-4 max-lg:duration-200 lg:static lg:z-auto lg:max-h-[calc(100vh-3rem)] lg:rounded-lg lg:border lg:shadow-none'
                : 'hidden max-h-[calc(100vh-3rem)] flex-col overflow-hidden rounded-lg border border-border bg-surface lg:flex'}
            >
              <div class="flex shrink-0 items-center gap-3 border-b border-border px-4 py-2.5">
                <!-- The panel is a region named by this heading at both breakpoints; it is not a modal dialog, since
                     focus is never trapped inside it. -->
                <h2 id="note-preview-heading" class="text-sm font-semibold text-foreground">{$t('note_preview.title')}</h2>
                <!-- The status copy gets a polite live region of its own: it only announces short phrases like "generating/incomplete/failed", while
                     the card body sits outside the live region so a reschedule does not read the whole HTML out again. -->
                <div aria-live="polite" class="ml-auto min-w-0 truncate text-right text-xs">
                  {#if previewStatus === 'incomplete'}
                    <p data-testid="note-preview-incomplete" role="status" class="text-warning">{$t('note_preview.incomplete')}</p>
                  {:else if previewStatus === 'error'}
                    <p data-testid="note-preview-error" role="alert" class="text-destructive-foreground">{$t('note_preview.failed')}</p>
                  {:else if previewStatus === 'loading' && !previewCards}
                    <p data-testid="note-preview-loading" role="status" class="text-muted-foreground">{$t('note_preview.loading')}</p>
                  {:else if previewStatus === 'ready' && manualPreviewStale}
                    <p data-testid="note-preview-stale" role="status" class="text-muted-foreground">{$t('note_preview.stale')}</p>
                  {/if}
                  {#if previewStatus === 'loading' && previewCards}
                    <p data-testid="note-preview-updating" role="status" class="text-muted-foreground">{$t('note_preview.updating')}</p>
                  {/if}
                </div>
                {#if !livePreview}
                  <Button variant="outline" size="xs" class="shrink-0" testId="note-preview-refresh"
                    disabled={previewStatus === 'loading'} onclick={refreshManualPreview}>
                    <RefreshCw class="size-3.5" aria-hidden="true" />
                    {$t('note_preview.refresh')}
                  </Button>
                {/if}
                <button
                  type="button"
                  data-testid="note-preview-close"
                  class="inline-flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                  aria-label={$t('note_preview.close')}
                  title={$t('note_preview.close')}
                  onclick={() => closePreview()}
                >
                  <X class="size-4" aria-hidden="true" />
                </button>
              </div>

              <!-- One card at a time: the bar names the shown card and steps through the cards. A single card needs neither. -->
              {#if shownCard && previewCount > 1}
                <div class="flex shrink-0 items-center gap-2 border-b border-border px-2 py-1.5" data-testid="note-preview-pager">
                  <button
                    type="button"
                    data-testid="note-preview-prev"
                    class="{pagerButton}"
                    aria-label={$t('note_preview.prev')}
                    title={$t('note_preview.prev')}
                    disabled={shownIndex === 0}
                    onclick={() => stepPreview(-1)}
                  >
                    <ChevronLeft class="size-4" aria-hidden="true" />
                  </button>
                  <p class="min-w-0 flex-1 truncate text-center text-xs" aria-live="polite">
                    <span data-testid="note-preview-position" class="font-medium text-foreground tabular-nums">
                      {$t('note_preview.position', { current: shownIndex + 1, total: previewCount })}
                    </span>
                    <span class="text-muted-foreground" aria-hidden="true"> · </span>
                    <span data-testid="note-preview-card-name" class="text-muted-foreground">{previewCardName(shownCard)}</span>
                  </p>
                  <button
                    type="button"
                    data-testid="note-preview-next"
                    class="{pagerButton}"
                    aria-label={$t('note_preview.next')}
                    title={$t('note_preview.next')}
                    disabled={shownIndex >= previewCount - 1}
                    onclick={() => stepPreview(1)}
                  >
                    <ChevronRight class="size-4" aria-hidden="true" />
                  </button>
                </div>
              {/if}

              <div class="min-h-0 flex-1 overflow-y-auto p-4 [scrollbar-gutter:stable]">
                {#if previewStatus === 'empty'}
                  <p data-testid="note-preview-empty" class="py-8 text-center text-sm text-muted-foreground">{$t(livePreview ? 'note_preview.empty' : 'note_preview.empty_manual')}</p>
                {/if}
                {#if shownCard}
                  {@const card = shownCard}
                  {@const index = shownIndex}
                  <!-- Keep the last result mounted while loading. Do not dim the old face while a replacement is rendering. -->
                  <div
                    data-testid="note-preview-result"
                    aria-busy={previewStatus === 'loading'}
                    class="space-y-4"
                  >
                      <div class="divide-y divide-border overflow-hidden rounded-md border border-border bg-background">
                        <div data-testid="note-preview-front-{index}" class="space-y-2 p-4">
                          <h3 class="text-xs font-medium text-muted-foreground">{$t('note_preview.front')}</h3>
                          <!-- Only the HTML returned by the preview API reaches the frame: the editor's raw fields never do. -->
                          <CardFrame
                            html={card.front.html}
                            css={faceStyle(NOTE_PREVIEW_CSS, card.front.css)}
                            bodyClass={card.front.body_class}
                            side="question"
                            mediaBase={card.front.media_base}
                            autoplay={card.front.autoplay ?? false}
                            avTags={card.front.av_tags ?? []}
                            title={$t('note_preview.front')}
                            focusAnswer={false}
                          />
                        </div>
                        <div data-testid="note-preview-back-{index}" class="space-y-2 p-4">
                          <h3 class="text-xs font-medium text-muted-foreground">{$t('note_preview.back')}</h3>
                          <!-- Only the HTML returned by the preview API reaches the frame: the editor's raw fields never do. -->
                          <CardFrame
                            html={card.back.html}
                            css={faceStyle(NOTE_PREVIEW_CSS, card.back.css)}
                            bodyClass={card.back.body_class}
                            side="answer"
                            mediaBase={card.back.media_base}
                            autoplay={card.back.autoplay ?? false}
                            avTags={card.back.av_tags ?? []}
                            title={$t('note_preview.back')}
                          />
                        </div>
                      </div>
                  </div>
                {/if}
              </div>
            </div>
          </div>
        {/if}
      </div>

      <!-- The action bar sticks to the bottom of the viewport: a long form does not have to be scrolled to the end before saving. -->
      <div class="sticky bottom-0 z-10 -mx-4 mt-8 flex flex-wrap items-center gap-3 border-t border-border bg-background/90 px-4 py-3 backdrop-blur-md sm:-mx-8 sm:px-8">
        <Button type="submit" size="lg" testId="note-submit" loading={saving} disabled={markdownUploads > 0}>
          {#if isCreate}
            <Plus class="size-4" aria-hidden="true" />
          {:else}
            <Check class="size-4" aria-hidden="true" />
          {/if}
          <span>{isCreate ? $t('note_create.submit') : $t('note_edit.save')}</span>
        </Button>
        <Button variant="ghost" size="lg" testId="note-cancel" onclick={() => navigate(returnTo)}>
          {$t('note_edit.cancel')}
        </Button>
        {#if !isCreate && note}
          <!-- Kept apart from save and cancel at the far end of the bar, so a destructive action is never the next
               button a hurried click lands on. -->
          <Button
            variant="danger-outline"
            size="lg"
            class="ml-auto"
            testId="note-delete"
            disabled={saving}
            onclick={() => {
              deleteError = '';
              deleteOpen = true;
            }}
          >
            <Trash2 class="size-4" aria-hidden="true" />
            <span>{$t('notes.delete')}</span>
          </Button>
        {/if}
      </div>
    </form>

    <Dialog
      open={deleteOpen}
      onOpenChange={(open) => {
        if (!open && !deleting) deleteOpen = false;
      }}
      title={$t('notes.delete_confirm')}
      description={$t('notes.delete_desc')}
      testId="note-edit-delete-dialog"
      size="sm"
    >
      {#if deleteError}
        <p role="alert" data-testid="note-edit-delete-error" class="text-sm text-destructive-foreground">{$t(deleteError)}</p>
      {/if}
      <div class="mt-2 flex items-center justify-end gap-2">
        <Button type="button" variant="outline" size="lg" disabled={deleting} onclick={() => (deleteOpen = false)}>
          {$t('note_edit.cancel')}
        </Button>
        <Button
          type="button"
          variant="danger"
          size="lg"
          testId="note-edit-delete-confirm"
          loading={deleting}
          onclick={() => void deleteCurrent()}
        >
          <Trash2 class="size-4" aria-hidden="true" />
          <span>{$t('notes.delete')}</span>
        </Button>
      </div>
    </Dialog>

    <Dialog
      open={conversion !== null}
      onOpenChange={(open) => {
        if (!open) conversion = null;
      }}
      title={$t(conversion?.to === 'html' ? 'note_edit.mode.convert_html' : 'note_edit.mode.replace_markdown')}
      description={$t(conversion?.to === 'html' ? 'note_edit.mode.convert_html_desc' : 'note_edit.mode.replace_markdown_desc')}
      testId="note-field-conversion-dialog"
      size="sm"
    >
      <div class="mt-2 flex items-center justify-end gap-2">
        <Button type="button" variant="outline" size="lg" testId="note-field-conversion-cancel" onclick={() => (conversion = null)}>
          {$t('note_edit.cancel')}
        </Button>
        <Button type="button" variant="danger" size="lg" testId="note-field-conversion-confirm" onclick={confirmConversion}>
          {$t('note_edit.mode.confirm')}
        </Button>
      </div>
    </Dialog>

    <Dialog
      open={leaveTarget !== null}
      onOpenChange={(open) => {
        if (!open) leaveTarget = null;
      }}
      title={$t('note_edit.leave.title')}
      description={$t('note_edit.leave.desc')}
      testId="note-edit-leave-dialog"
      size="sm"
    >
      <div class="mt-2 flex items-center justify-end gap-2">
        <Button type="button" variant="outline" size="lg" testId="note-edit-leave-cancel" onclick={() => (leaveTarget = null)}>
          {$t('note_edit.cancel')}
        </Button>
        <Button
          type="button"
          variant="danger"
          size="lg"
          testId="note-edit-leave-confirm"
          onclick={() => {
            const target = leaveTarget;
            leaveTarget = null;
            if (target) navigate(target);
          }}
        >
          {$t('note_edit.leave.confirm')}
        </Button>
      </div>
    </Dialog>

  {/if}
  </div>
  </div>
</Page>
</div>
