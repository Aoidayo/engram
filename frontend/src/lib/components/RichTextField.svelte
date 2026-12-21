<script lang="ts">
  /**
   * RichTextField edits one note field inside the sandboxed editing frame.
   *
   * The field's HTML never enters the parent DOM: the frame receives it with `load`, the toolbar in
   * this component sends `command`, and the frame posts the new HTML back with `change`. That is
   * the same isolation as the card frame — the field may contain markup a note author wrote, and
   * only the sandbox may render it.
   *
   * The toolbar acts on the frame's own selection. Commands therefore carry only their argument; the
   * frame keeps the last caret it saw, so a click that moves focus into the toolbar does not lose
   * the insertion point.
   */
  import { blockFrameURL, type prepareFrames } from '../blockFrames';
  import { appVersion } from '../version';
  import { t, localeStore } from '../i18n';
  import { handleTextareaTab } from '../text-indent';
  import { pickerErrorKeyFor, uploadErrorKeyFor } from '../media-upload';
  import { apiClient, type MediaItem } from '../api';
  import { NOTE_PREVIEW_CSS } from '../card-frame';
  import CardFrame from './CardFrame.svelte';
  import { toast } from './ui/toast';
  import Dialog from './ui/Dialog.svelte';
  import MediaPicker from './MediaPicker.svelte';
  import Button from './ui/Button.svelte';
  import Checkbox from './ui/Checkbox.svelte';
  import type { MediaReference } from '../../editframe/runtime';
  import {
    TextAlignCenter as AlignCenter,
    TextAlignJustify as AlignJustify,
    TextAlignEnd as AlignRight,
    TextAlignStart as AlignLeft,
    Bold,
    ChevronDown,
    ChevronUp,
    CodeXml,
    FileCode,
    SquareCode,
    Highlighter,
    ImagePlus,
    Images,
    Italic,
    Languages,
    List,
    ListIndentDecrease,
    ListIndentIncrease,
    ListOrdered,
    Music,
    Palette,
    RemoveFormatting,
    Sigma,
    Speech,
    SquareSigma,
    Subscript,
    Superscript,
    Underline,
    WrapText,
  } from '@lucide/svelte';

  /** The per-field presentation options a note type's field entry can carry. */
  export interface RichFieldOptions {
    /** Keep the value when the host starts a new note. */
    sticky?: boolean;
    /** Start folded; the writer unfolds the field to edit it. */
    collapsed?: boolean;
    /** The field holds plain text: a textarea instead of rich content, and no formatting toolbar. */
    plainText?: boolean;
    /** Right-to-left writing direction. */
    rtl?: boolean;
    /** CSS font family applied to the editing surface. */
    font?: string;
    /** Font size in px; 0 or absent means the default. */
    size?: number;
    /** Shown in the field while it is empty. */
    description?: string;
  }

  interface Props {
    frames?: ReturnType<typeof prepareFrames>;
    value: string;
    /** The field's visible name, used to name each action for assistive technology. */
    label: string;
    testId: string;
    onvalue: (value: string) => void;
    /** Presentation options of this field; absent means the defaults (rich, expanded, left to right). */
    blocks?: boolean;
    cloze?: boolean;
    onescape?: () => void;
    options?: RichFieldOptions;
    /** Uploads one file and returns its URL, deck media name and detected mime type. */
    upload?: (file: File) => Promise<MediaReference>;
    /**
     * Registers the deck-scoped name of an item chosen from the media library and returns the media reference to insert.
     * Without it the toolbar has no "insert from library" button.
     */
    pickMedia?: (item: MediaItem) => Promise<MediaReference>;
    /** Public id of the deck being edited, used to scope the library picker's deck filter. */
    mediaDeckId?: string;
    /**
     * The deck's frame media base (`/fm/<token>/`). A field refers to media by deck-scoped name and the sandboxed frame has
     * no session cookie, so without the base the frame shows every stored image as broken.
     */
    mediaBase?: string;
  }

  let { frames, blocks=false, cloze=false, onescape, value, label, testId, onvalue, options = {}, upload, pickMedia, mediaDeckId = '', mediaBase = '' }: Props = $props();

  // The version segment only busts the iframe cache; a build without an injected version uses a fixed placeholder.
  let fallback = $state(false);
  const useBlocks = $derived(blocks && !fallback && !options.plainText);
  const src = $derived(useBlocks ? blockFrameURL() : `/edit-frame/${encodeURIComponent(appVersion() || 'dev')}`);

  let iframe = $state<HTMLIFrameElement | null>(null);
  let ready = $state(false);
  // The frame that confirmed the page theme. Until the current frame has, it stays hidden: its document
  // starts with a light color-scheme, and a frame whose color-scheme differs from the page's is painted
  // with an opaque canvas, so a dark page would show a white box until the theme arrives. Keying it on
  // the element means a frame created again by expanding the field starts hidden too.
  let themedFrame = $state<HTMLIFrameElement | null>(null);
  const frameShown = $derived(iframe !== null && themedFrame === iframe);
  let height = $state(0);
  let sourceOpen = $state(false);
  /** Line wrapping of the editing surface; applies to the rich surface and both textareas. */
  let wrapped = $state(true);
  // svelte-ignore state_referenced_locally
  let expanded = $state(!(options.collapsed ?? false));
  let fileInput = $state<HTMLInputElement | null>(null);
  let pickerOpen = $state(false);
  let audioInput = $state<HTMLInputElement | null>(null);
  let audioOpen = $state(false);
  let audioFile = $state<File | null>(null);
  let audioStart = $state('');
  let audioEnd = $state('');
  let audioRate = $state('');
  let audioLoop = $state(false);
  let audioBusy = $state(false);
  // The ruby and speech dialogs. The text inputs start from the frame's selection, which the frame reports on request.
  let rubyOpen = $state(false);
  let rubyBase = $state('');
  let rubyReading = $state('');
  let ttsOpen = $state(false);
  let ttsText = $state('');
  let ttsLang = $state('');
  let ttsSpeed = $state('');
  let ttsVisible = $state(true);
  /** The dialog waiting for the frame's `selection` reply. */
  type SelectionDialog = 'ruby' | 'tts' | 'code' | 'markdown';
  let awaitingSelection: SelectionDialog | null = null;
  let codeOpen = $state(false);
  let codeText = $state('');
  let codeLanguage = $state('');
  let markdownOpen = $state(false);
  let markdownText = $state('');
  let editingMarkdown = $state(false);
  let markdownResult = $state<{ source: string; html: string } | null>(null);
  let markdownError = $state(false);
  let markdownRetry = $state(0);
  const markdownReady = $derived(markdownResult?.source === markdownText && !!markdownResult.html.trim());

  $effect(() => {
    if (!markdownOpen) return;
    const source = markdownText;
    const deckId = mediaDeckId;
    void markdownRetry;
    markdownResult = null;
    markdownError = false;
    if (!source.trim()) return;
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const { html } = await apiClient.previewMarkdownBlock(deckId, source, controller.signal);
        if (!controller.signal.aborted) markdownResult = { source, html };
      } catch {
        if (!controller.signal.aborted) markdownError = true;
      }
    }, 250);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  });
  const codeLanguages = [
    ['java', 'Java'], ['go', 'Go'], ['python', 'Python'], ['sql', 'SQL'],
    ['javascript', 'JavaScript'], ['typescript', 'TypeScript'], ['bash', 'Bash'],
    ['c', 'C'], ['cpp', 'C++'], ['css', 'CSS'], ['json', 'JSON'],
    ['kotlin', 'Kotlin'], ['rust', 'Rust'], ['xml', 'HTML / XML'], ['yaml', 'YAML'],
  ];
  let disposed = false;

  // The value the frame last reported. A `value` prop equal to it came from this field, so echoing it
  // back with `load` would reset the caret on every keystroke. `null` means the frame has not reported
  // anything yet, so the first load always happens even for an empty field.
  let lastEcho: string | null = null;
  let loadedSignature = '';
  /** The media base the frame last received; a different one forces a reload. */
  let loadedMediaBase = '';

  const plainText = $derived(options.plainText ?? false);
  const rtl = $derived(options.rtl ?? false);
  const font = $derived(options.font ?? '');
  const size = $derived(options.size ?? 0);
  const description = $derived(options.description ?? '');

  const toolbarButton =
    'inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40';

  // Groups read as groups through the extra leading space of their first control. A separator
  // element cannot stay inside a wrapping row: it ends a row as a stranded vertical bar.
  const groupStart = 'ms-1 @max-sm:ms-0';

  /** One toolbar action: the command name the frame understands and its accessible label key. */
  interface Action {
    id: string;
    name: string;
    Icon: typeof Bold;
    label: string;
    shortcut?: string;
    extra?: Record<string, unknown>;
  }

  const inlineActions: Action[] = [
    { id: 'bold', name: 'bold', Icon: Bold, label: 'editor.bold', shortcut: 'Control+B Meta+B' },
    { id: 'italic', name: 'italic', Icon: Italic, label: 'editor.italic', shortcut: 'Control+I Meta+I' },
    { id: 'underline', name: 'underline', Icon: Underline, label: 'editor.underline', shortcut: 'Control+U Meta+U' },
    { id: 'superscript', name: 'superscript', Icon: Superscript, label: 'editor.superscript' },
    { id: 'subscript', name: 'subscript', Icon: Subscript, label: 'editor.subscript' },
    { id: 'clear', name: 'clearFormatting', Icon: RemoveFormatting, label: 'editor.clear_formatting' },
  ];

  const listActions: Action[] = [
    { id: 'bullet', name: 'unorderedList', Icon: List, label: 'editor.bullet_list' },
    { id: 'ordered', name: 'orderedList', Icon: ListOrdered, label: 'editor.ordered_list' },
  ];

  const alignActions: Action[] = [
    { id: 'align_left', name: 'align', Icon: AlignLeft, label: 'editor.align_left', extra: { value: 'left' } },
    { id: 'align_center', name: 'align', Icon: AlignCenter, label: 'editor.align_center', extra: { value: 'center' } },
    { id: 'align_right', name: 'align', Icon: AlignRight, label: 'editor.align_right', extra: { value: 'right' } },
    { id: 'align_justify', name: 'align', Icon: AlignJustify, label: 'editor.align_justify', extra: { value: 'justify' } },
  ];

  const indentActions: Action[] = [
    { id: 'indent', name: 'indent', Icon: ListIndentIncrease, label: 'editor.indent', extra: { delta: 1 } },
    { id: 'outdent', name: 'indent', Icon: ListIndentDecrease, label: 'editor.outdent', extra: { delta: -1 } },
  ];

  const insertActions: Action[] = [
    { id: 'mathjax_inline', name: 'mathjaxInline', Icon: Sigma, label: 'editor.mathjax_inline' },
    { id: 'mathjax_block', name: 'mathjaxBlock', Icon: SquareSigma, label: 'editor.mathjax_block' },
    { id: 'latex', name: 'latex', Icon: CodeXml, label: 'editor.latex' },
    { id: 'cloze', name: 'cloze', Icon: ChevronUp, label: 'editor.cloze_next', shortcut: 'Control+Shift+C Meta+Shift+C' },
    { id: 'cloze_same', name: 'clozeSame', Icon: ChevronDown, label: 'editor.cloze_same', shortcut: 'Control+Alt+Shift+C Meta+Alt+Shift+C' },
  ];

  function send(message: Record<string, unknown>): void {
    iframe?.contentWindow?.postMessage(message, '*');
  }

  const frameThemeTokens = ['background', 'foreground', 'surface', 'muted', 'muted-foreground', 'border', 'input', 'ring', 'popover', 'selected', 'radius'] as const;
  function frameTheme(): Record<string, string> {
    if (!useBlocks) return {};
    const style = getComputedStyle(document.documentElement);
    return Object.fromEntries(frameThemeTokens.map((name) => [name, style.getPropertyValue('--' + name).trim()]));
  }

  function sendTheme(): void {
    if (!ready) return;
    send({ type: 'theme', dark: document.documentElement.classList.contains('dark'), tokens: frameTheme() });
  }

  function sendLoad(html: string): void {
    send({
      type: 'load', locale: $localeStore, cloze, library: !!pickMedia, canUpload: !!upload,
      libraryLabel: $t('media.open'),
      tokens: frameTheme(),
      html,
      plainText,
      rtl,
      font,
      size,
      description,
      dark: document.documentElement.classList.contains('dark'),
      source: sourceOpen,
      mediaBase,
      imageResizeLabel: $t('editor.resize_image'),
    });
    loadedSignature = signature(html);
    loadedMediaBase = mediaBase;
  }

  function signature(html: string): string {
    return JSON.stringify({ html, plainText, rtl, font, size, description });
  }

  function command(name: string, extra: Record<string, unknown> = {}): void {
    if (!ready) return;
    send({ type: 'command', name, ...extra });
  }

  function toggleSource(): void {
    if (plainText) return;
    sourceOpen = !sourceOpen;
    if (ready) send({ type: 'source', open: sourceOpen });
    if (!ready) sendLoad(value);
  }

  function sendWrap(): void {
    if (!ready) return;
    send({ type: 'wrap', wrapped });
  }

  /** Wrapping is a display choice rather than a formatting command, so it also works in source mode. */
  function toggleWrap(): void {
    wrapped = !wrapped;
    sendWrap();
  }

  function applyColor(property: 'textColor' | 'highlight', event: Event): void {
    const input = event.currentTarget as HTMLInputElement;
    command(property, { color: input.value });
  }

  async function uploadFile(file: File): Promise<void> {
    const uploader = upload;
    if (!uploader) return;
    try {
      const media = await uploader(file);
      if (disposed) return;
      command('insertMedia', { media });
    } catch (err) {
      if (disposed) return;
      toast.error($t(uploadErrorKeyFor(err)));
    }
  }

  /**
   * Inserts one item chosen from the media library. The caller registers the deck-scoped name first, and the frame's saved
   * caret is untouched by the dialog, so the insert lands where the author was writing; a rejected registration reports
   * the failure and leaves the picker open.
   */
  async function chooseFromLibrary(item: MediaItem): Promise<void> {
    const picker = pickMedia;
    if (!picker) return;
    try {
      const media = await picker(item);
      if (disposed) return;
      command('insertMedia', { media });
      pickerOpen = false;
    } catch (err) {
      if (disposed) return;
      toast.error($t(pickerErrorKeyFor(err)));
      throw err;
    }
  }

  function pickFile(): void {
    fileInput?.click();
  }

  function onFileChosen(event: Event): void {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (file) void uploadFile(file);
  }

  /** A non-negative decimal, or empty for "not set". */
  function segmentNumber(raw: string): boolean {
    const value = raw.trim();
    return value === '' || /^\d+(\.\d+)?$/.test(value);
  }

  const audioNumberInvalid = $derived(!segmentNumber(audioStart) || !segmentNumber(audioEnd) || !segmentNumber(audioRate));
  const audioRangeInvalid = $derived(
    audioStart.trim() !== '' && audioEnd.trim() !== '' && Number(audioEnd) <= Number(audioStart),
  );
  const audioCanInsert = $derived(audioFile !== null && !audioBusy && !audioNumberInvalid && !audioRangeInvalid);

  function openAudio(): void {
    audioFile = null;
    audioStart = '';
    audioEnd = '';
    audioRate = '';
    audioLoop = false;
    audioOpen = true;
  }

  function pickAudio(): void {
    audioInput?.click();
  }

  function onAudioChosen(event: Event): void {
    const input = event.currentTarget as HTMLInputElement;
    audioFile = input.files?.[0] ?? null;
    input.value = '';
  }

  // The language a speech insert used last, offered again for the next one: a deck is usually in one language.
  const TTS_LANG_STORAGE_KEY = 'engram-editor-tts-lang';
  const TTS_LANGS = ['zh_CN', 'zh_TW', 'ja_JP', 'ko_KR', 'en_US', 'en_GB', 'fr_FR', 'de_DE', 'es_ES', 'it_IT', 'ru_RU'];

  const ttsLangInvalid = $derived(ttsLang.trim() !== '' && !/^[A-Za-z]{2,3}(?:[_-][A-Za-z0-9]{2,8})*$/.test(ttsLang.trim()));
  const ttsSpeedInvalid = $derived(!segmentNumber(ttsSpeed) || (ttsSpeed.trim() !== '' && Number(ttsSpeed) <= 0));
  const ttsCanInsert = $derived(ttsText.trim() !== '' && ttsLang.trim() !== '' && !ttsLangInvalid && !ttsSpeedInvalid);
  const rubyCanInsert = $derived(rubyBase.trim() !== '' && rubyReading.trim() !== '');

  /**
   * Opens the insert dialog once the frame has said what is selected, so the text input starts from the
   * selection the insert will replace. Without a ready frame there is no selection to ask about.
   */
  function openWithSelection(dialog: SelectionDialog): void {
    if (!ready) {
      showDialog(dialog, '');
      return;
    }
    awaitingSelection = dialog;
    send({ type: 'selection', purpose: dialog });
  }

  function showDialog(dialog: SelectionDialog, selected: string, lang = '', replaceMarkdown = false): void {
    if (dialog === 'code') {
      codeText = selected;
      codeLanguage = lang;
      codeOpen = true;
      return;
    }
    if (dialog === 'markdown') {
      editingMarkdown = replaceMarkdown;
      markdownText = selected;
      markdownResult = null;
      markdownError = false;
      markdownOpen = true;
      return;
    }
    const text = selected.trim();
    if (dialog === 'ruby') {
      rubyBase = text;
      rubyReading = '';
      rubyOpen = true;
      return;
    }
    ttsText = text;
    ttsSpeed = '';
    ttsVisible = true;
    try {
      ttsLang = window.localStorage.getItem(TTS_LANG_STORAGE_KEY) ?? '';
    } catch {
      ttsLang = '';
    }
    ttsOpen = true;
  }

  function insertCode(): void {
    if (!codeText.trim()) return;
    command('insertCodeBlock', { text: codeText, lang: codeLanguage });
    codeOpen = false;
  }

  function insertMarkdown(): void {
    if (!ready || !markdownResult || !markdownReady) return;
    command('insertMarkdownBlock', { value: markdownResult.html, text: markdownResult.source });
    markdownOpen = false;
  }

  function insertRuby(): void {
    if (!rubyCanInsert) return;
    command('insertRuby', { base: rubyBase.trim(), reading: rubyReading.trim() });
    rubyOpen = false;
  }

  function insertTts(): void {
    if (!ttsCanInsert) return;
    const lang = ttsLang.trim().replaceAll('-', '_');
    command('insertTts', { text: ttsText.trim(), lang, speed: ttsSpeed.trim(), visible: ttsVisible });
    try {
      window.localStorage.setItem(TTS_LANG_STORAGE_KEY, lang);
    } catch {
      // Storage unavailable: the next dialog starts empty.
    }
    ttsOpen = false;
  }

  /**
   * Uploads the chosen sound and inserts Anki's [sound:] tag with the segment attributes the dialog collected.
   * The upload has to finish inside the frame's saved caret, so the command carries the finished media reference.
   */
  async function insertAudio(): Promise<void> {
    const file = audioFile;
    const uploader = upload;
    if (!file || !uploader || !audioCanInsert) return;
    audioBusy = true;
    try {
      const media = await uploader(file);
      if (disposed) return;
      command('insertAudio', {
        media,
        start: audioStart.trim(),
        end: audioEnd.trim(),
        rate: audioRate.trim(),
        loop: audioLoop,
      });
      audioOpen = false;
    } catch (err) {
      if (disposed) return;
      toast.error($t(uploadErrorKeyFor(err)));
    } finally {
      audioBusy = false;
    }
  }

  /**
   * The frame's height; a fixed floor keeps an empty field usable, and the iframe never grows
   * unbounded because the frame reports its own content height.
   */
  const frameHeight = $derived(Math.max(height, 80));

  function isRecord(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null;
  }

  async function handleUpload(id: string, file: File): Promise<void> {
    if (!upload) {
      send({ type: 'uploadError', id, code: 'no_uploader' });
      return;
    }
    try {
      // Read native clipboard files before handing them to fetch. Chromium can fail to stream a Finder file
      // sent across the sandbox boundary even though the bytes can be read and copied into a regular File.
      const payload = file.type.startsWith('image/')
        ? new File([await file.arrayBuffer()], file.name, { type: file.type, lastModified: file.lastModified })
        : file;
      if (disposed) return;
      const media = await upload(payload);
      if (disposed) return;
      send({ type: 'uploaded', id, ...media });
    } catch (err) {
      if (disposed) return;
      send({ type: 'uploadError', id, code: err instanceof Error ? err.name : '' });
      toast.error($t(uploadErrorKeyFor(err)));
    }
  }

  async function copyCode(text: string): Promise<void> {
    try {
      await navigator.clipboard.writeText(text);
      toast.success($t('blocks.code_copied'));
    } catch {
      toast.error($t('notes.copy_failed'));
    }
  }

  function mountBlockFrame(host: HTMLElement) {
    const prepared = frames?.take(host, () => {
      iframe = null;
      ready = false;
      themedFrame = null;
    });
    const frame = prepared?.frame ?? document.createElement('iframe');
    if (!prepared) {
      frame.setAttribute('sandbox', 'allow-scripts');
      frame.allow = 'autoplay';
      frame.src = src;
      host.append(frame);
    }
    iframe = frame;
    if (prepared?.ready) {
      ready = true;
      loadedSignature = '';
      sendTheme();
      sendWrap();
    }
    $effect(() => {
      frame.title = label;
      frame.dataset.testid = testId;
      frame.className = 'block w-full border-0 bg-transparent' + (frameShown ? '' : ' invisible');
      frame.style.height = frameHeight + 'px';
    });
    return { destroy() {
      if (prepared) prepared.destroy();
      else frame.remove();
      if (iframe === frame) {
        iframe = null;
        ready = false;
      }
    } };
  }

  function onMessage(event: MessageEvent): void {
    const frame = iframe;
    if (!frame || event.source !== frame.contentWindow) return;
    const data: unknown = event.data;
    if (!isRecord(data) || typeof data.type !== 'string') return;

    switch (data.type) {
      case 'fallback':
        if (useBlocks) { ready=false; fallback=true; themedFrame=null; }
        return;
      case 'escape': onescape?.(); return;
      case 'markdownDialog':
        if (useBlocks && typeof data.source==='string') showDialog('markdown',data.source,'',!!data.source);
        return;
      case 'mediaLibrary':
        if (useBlocks && pickMedia) pickerOpen = true;
        return;
      case 'copyCode':
        if (useBlocks && typeof data.text === 'string') void copyCode(data.text);
        return;
      case 'ready':
        ready = true;
        loadedSignature = '';
        // The frame reloaded (or announced itself for the first time): send the current value even when
        // it is empty, because the presentation options still have to reach the new document.
        lastEcho = null;
        sendTheme();
        sendWrap();
        return;
      case 'change':
        if (typeof data.html !== 'string') return;
        lastEcho = data.html;
        onvalue(data.html);
        return;
      case 'themed':
        themedFrame = frame;
        return;
      case 'height':
        if (typeof data.px === 'number' && Number.isFinite(data.px) && data.px >= 0 && data.px <= 100000) {
          height = Math.round(data.px);
        }
        return;
      case 'selection': {
        const dialog = awaitingSelection;
        awaitingSelection = null;
        if (dialog) showDialog(dialog, typeof data.text === 'string' ? data.text : '',
          typeof data.lang === 'string' ? data.lang : '', data.editingMarkdown === true);
        return;
      }
      case 'upload': {
        if (typeof data.id !== 'string' || !(data.file instanceof File) || typeof data.kind !== 'string') return;
        void handleUpload(data.id, data.file);
        return;
      }
      default:
        return;
    }
  }

  /** Clears the field for a new note; a sticky field keeps what it held. */
  export function reset(): void {
    if (options.sticky) return;
    sourceOpen = false;
    lastEcho = null;
    onvalue('');
    if (ready) sendLoad('');
    else loadedSignature = '';
  }

  /** Replaces the field's value through the frame, e.g. when the host loads another note. */
  export function load(html: string): void {
    lastEcho = html;
    if (ready) sendLoad(html);
  }

  // One load per value/presentation change. The echo of a `change` the frame itself reported is
  // skipped, so typing never reloads the document and never moves the caret.
  $effect(() => {
    void [value, plainText, rtl, font, size, description, ready, mediaBase];
    if (!ready) return;
    // The base usually arrives after the first load. The frame resolves names only while it parses the field, so a new
    // base always reloads, even when the value is the frame's own echo.
    if (mediaBase !== loadedMediaBase) {
      sendLoad(value);
      return;
    }
    if (lastEcho !== null && value === lastEcho) {
      loadedSignature = signature(value);
      return;
    }
    if (signature(value) === loadedSignature) return;
    sendLoad(value);
  });

  $effect(() => {
    void document.documentElement.classList.contains('dark');
    sendTheme();
    const observer = new MutationObserver(() => sendTheme());
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
    return () => observer.disconnect();
  });

  $effect(() => {
    window.addEventListener('message', onMessage);
    const dismiss = () => { if (useBlocks) send({ type: 'dismissBlockMenu' }); };
    window.addEventListener('pointerdown', dismiss, true);
    return () => {
      disposed = true;
      window.removeEventListener('message', onMessage);
      window.removeEventListener('pointerdown', dismiss, true);
    };
  });
</script>

{#snippet wrapButton()}
  <button
    type="button"
    class={toolbarButton}
    data-testid="{testId}-wrap-toggle"
    aria-label={$t('editor.wrap.label', { field: label })}
    title={$t('editor.wrap.label', { field: label })}
    aria-pressed={wrapped}
    onmousedown={(event) => event.preventDefault()}
    onclick={toggleWrap}
  >
    <WrapText class="size-4" aria-hidden="true" />
  </button>
{/snippet}

<div class="field-frame @container" class:block-field-shell={useBlocks} data-testid="{testId}-frame">
  {#if fallback}<p class="p-2 text-xs text-muted-foreground">{$t('blocks.fallback')}</p>{/if}
  {#if useBlocks}
    <!-- The block frame renders one toolbar, including the media controls. -->
  {:else if !plainText}
    <div
      class="field-frame-header flex flex-wrap items-center gap-x-0.5 gap-y-1 px-1.5 py-1 @max-sm:gap-x-1"
      role="group"
      aria-label={$t('editor.toolbar', { field: label })}
      data-testid="{testId}-toolbar"
    >
      {#each inlineActions as action (action.id)}
        <button
          type="button"
          class={toolbarButton}
          data-testid="{testId}-format-{action.id}"
          aria-label={$t(action.label, { field: label })}
          title={$t(action.label, { field: label })}
          aria-keyshortcuts={action.shortcut}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => command(action.name, action.extra)}
        >
          <action.Icon class="size-4" aria-hidden="true" />
        </button>
      {/each}
      <label
        class="{toolbarButton} relative {sourceOpen ? 'pointer-events-none opacity-40' : ''}"
        title={$t('editor.text_color', { field: label })}
      >
        <Palette class="size-4" aria-hidden="true" />
        <input
          type="color"
          class="absolute inset-0 m-0 size-full cursor-pointer border-0 p-0 opacity-0"
          data-testid="{testId}-text-color"
          aria-label={$t('editor.text_color', { field: label })}
          disabled={sourceOpen}
          oninput={(event) => applyColor('textColor', event)}
        />
      </label>
      <label
        class="{toolbarButton} relative {sourceOpen ? 'pointer-events-none opacity-40' : ''}"
        title={$t('editor.highlight', { field: label })}
      >
        <Highlighter class="size-4" aria-hidden="true" />
        <input
          type="color"
          class="absolute inset-0 m-0 size-full cursor-pointer border-0 p-0 opacity-0"
          data-testid="{testId}-highlight"
          aria-label={$t('editor.highlight', { field: label })}
          value="#fff59d"
          disabled={sourceOpen}
          oninput={(event) => applyColor('highlight', event)}
        />
      </label>
      {#each listActions as action, index (action.id)}
        <button
          type="button"
          class="{toolbarButton} {index === 0 ? groupStart : ''}"
          data-testid="{testId}-format-{action.id}"
          aria-label={$t(action.label, { field: label })}
          title={$t(action.label, { field: label })}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => command(action.name, action.extra)}
        >
          <action.Icon class="size-4" aria-hidden="true" />
        </button>
      {/each}
      {#each alignActions as action, index (action.id)}
        <button
          type="button"
          class="{toolbarButton} {index === 0 ? groupStart : ''}"
          data-testid="{testId}-format-{action.id}"
          aria-label={$t(action.label, { field: label })}
          title={$t(action.label, { field: label })}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => command(action.name, action.extra)}
        >
          <action.Icon class="size-4" aria-hidden="true" />
        </button>
      {/each}
      {#each indentActions as action (action.id)}
        <button
          type="button"
          class={toolbarButton}
          data-testid="{testId}-format-{action.id}"
          aria-label={$t(action.label, { field: label })}
          title={$t(action.label, { field: label })}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => command(action.name, action.extra)}
        >
          <action.Icon class="size-4" aria-hidden="true" />
        </button>
      {/each}
      <button
        type="button"
        class="{toolbarButton} {groupStart}"
        data-testid="{testId}-insert-image"
        aria-label={$t('editor.insert_image', { field: label })}
        title={$t('editor.insert_image', { field: label })}
        disabled={sourceOpen}
        onmousedown={(event) => event.preventDefault()}
        onclick={pickFile}
      >
        <ImagePlus class="size-4" aria-hidden="true" />
      </button>
      <button
        type="button"
        class={toolbarButton}
        data-testid="{testId}-insert-audio"
        aria-label={$t('editor.audio.open', { field: label })}
        title={$t('editor.audio.open', { field: label })}
        disabled={sourceOpen}
        onmousedown={(event) => event.preventDefault()}
        onclick={openAudio}
      >
        <Music class="size-4" aria-hidden="true" />
      </button>
      {#if pickMedia}
        <button
          type="button"
          class={toolbarButton}
          data-testid="{testId}-insert-library"
          aria-label={$t('media.open')}
          title={$t('media.open')}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => (pickerOpen = true)}
        >
          <Images class="size-4" aria-hidden="true" />
        </button>
      {/if}
      <button
        type="button"
        class={toolbarButton}
        data-testid="{testId}-insert-ruby"
        aria-label={$t('editor.ruby.open', { field: label })}
        title={$t('editor.ruby.open', { field: label })}
        disabled={sourceOpen}
        onmousedown={(event) => event.preventDefault()}
        onclick={() => openWithSelection('ruby')}
      >
        <Languages class="size-4" aria-hidden="true" />
      </button>
      <button
        type="button"
        class={toolbarButton}
        data-testid="{testId}-insert-tts"
        aria-label={$t('editor.tts.open', { field: label })}
        title={$t('editor.tts.open', { field: label })}
        disabled={sourceOpen}
        onmousedown={(event) => event.preventDefault()}
        onclick={() => openWithSelection('tts')}
      >
        <Speech class="size-4" aria-hidden="true" />
      </button>
      <button
        type="button"
        class="{toolbarButton} w-auto gap-1 px-1.5"
        data-testid="{testId}-insert-code"
        aria-label={$t('editor.code.open')}
        title={$t('editor.code.open')}
        disabled={sourceOpen || !ready}
        onmousedown={(event) => event.preventDefault()}
        onclick={() => openWithSelection('code')}
      >
        <SquareCode class="size-4 shrink-0" aria-hidden="true" />
        <span class="whitespace-nowrap text-xs font-medium">{$t('editor.code.open')}</span>
      </button>
      {#if mediaDeckId}
        <button
          type="button"
          class="{toolbarButton} w-auto gap-1 px-1.5"
          data-testid="{testId}-insert-markdown"
          aria-label={$t('editor.markdown_block.open')}
          title={$t('editor.markdown_block.open')}
          disabled={sourceOpen || !ready}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => openWithSelection('markdown')}
        >
          <FileCode class="size-4 shrink-0" aria-hidden="true" />
          <span class="whitespace-nowrap text-xs font-medium">{$t('editor.markdown_block.open')}</span>
        </button>
      {/if}
      {#each insertActions as action (action.id)}
        <button
          type="button"
          class={toolbarButton}
          data-testid="{testId}-format-{action.id}"
          aria-label={$t(action.label, { field: label })}
          title={$t(action.label, { field: label })}
          aria-keyshortcuts={action.shortcut}
          disabled={sourceOpen}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => command(action.name, action.extra)}
        >
          <action.Icon class="size-4" aria-hidden="true" />
        </button>
      {/each}
      <button
        type="button"
        class="{toolbarButton} {groupStart}"
        data-testid="{testId}-source-toggle"
        aria-label={$t('editor.source.toggle', { field: label })}
        title={$t('editor.source.toggle', { field: label })}
        aria-pressed={sourceOpen}
        onmousedown={(event) => event.preventDefault()}
        onclick={toggleSource}
      >
        <CodeXml class="size-4" aria-hidden="true" />
      </button>
      {@render wrapButton()}
    </div>
    {#if sourceOpen}
      <p class="px-1.5 pb-1 text-xs text-muted-foreground" data-testid="{testId}-source-hint">
        {$t('editor.source.hint')}
      </p>
    {/if}
  {:else}
    <!-- A plain-text field has no formatting, but wrapping is a display choice it shares. -->
    <div class="field-frame-header flex items-center justify-end px-1.5 py-1" data-testid="{testId}-plain-toolbar">
      {@render wrapButton()}
    </div>
  {/if}
  {#if options.collapsed}
    <!-- Only a collapsible field has this row: an empty row would draw a strip between the toolbar and the text. -->
    <div class="flex items-center justify-end gap-1 px-1.5 py-0.5">
      <button
        type="button"
        class={toolbarButton}
        data-testid="{testId}-collapse-toggle"
        aria-label={$t(expanded ? 'editor.collapsed.hide' : 'editor.collapsed.show', { field: label })}
        title={$t(expanded ? 'editor.collapsed.hide' : 'editor.collapsed.show', { field: label })}
        aria-expanded={expanded}
        onclick={() => (expanded = !expanded)}
      >
        {#if expanded}
          <ChevronUp class="size-4" aria-hidden="true" />
        {:else}
          <ChevronDown class="size-4" aria-hidden="true" />
        {/if}
      </button>
    </div>
  {/if}
  {#if expanded && useBlocks}
    <div class="contents" use:mountBlockFrame></div>
  {:else if expanded}
    <iframe
      bind:this={iframe}
      class="block w-full border-0 bg-transparent {frameShown ? '' : 'invisible'}"
      sandbox="allow-scripts"
      allow="autoplay"
      title={label}
      {src}
      data-testid={testId}
      style:height={`${frameHeight}px`}
    ></iframe>
  {/if}
</div>

<input
  bind:this={fileInput}
  type="file"
  accept="image/*,audio/*,video/*"
  class="hidden"
  tabindex="-1"
  aria-hidden="true"
  data-testid="{testId}-file-input"
  onchange={onFileChosen}
/>

<input
  bind:this={audioInput}
  type="file"
  accept="audio/*"
  class="hidden"
  tabindex="-1"
  aria-hidden="true"
  data-testid="{testId}-audio-input"
  onchange={onAudioChosen}
/>

<Dialog
  bind:open={audioOpen}
  title={$t('editor.audio.open', { field: label })}
  description={$t('editor.audio.hint')}
  testId="{testId}-audio-dialog"
>
  <form class="space-y-4" onsubmit={(event) => { event.preventDefault(); void insertAudio(); }}>
    <div>
      <span class="block text-sm font-medium text-foreground">{$t('editor.audio.file')}</span>
      <div class="mt-1.5 flex flex-wrap items-center gap-2">
        <Button type="button" variant="outline" size="sm" testId="{testId}-audio-choose" onclick={pickAudio}>
          {$t('editor.audio.choose')}
        </Button>
        <span class="min-w-0 truncate text-sm text-muted-foreground" data-testid="{testId}-audio-name">
          {audioFile?.name ?? $t('editor.audio.none')}
        </span>
      </div>
    </div>
    <div class="grid grid-cols-2 gap-3 sm:grid-cols-3">
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.audio.start')}</span>
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-audio-start"
          inputmode="decimal"
          spellcheck="false"
          aria-invalid={!segmentNumber(audioStart)}
          bind:value={audioStart}
        />
      </label>
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.audio.end')}</span>
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-audio-end"
          inputmode="decimal"
          spellcheck="false"
          aria-invalid={!segmentNumber(audioEnd) || audioRangeInvalid}
          bind:value={audioEnd}
        />
      </label>
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.audio.rate')}</span>
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-audio-rate"
          inputmode="decimal"
          spellcheck="false"
          aria-invalid={!segmentNumber(audioRate)}
          bind:value={audioRate}
        />
      </label>
    </div>
    {#if audioNumberInvalid}
      <p role="alert" class="text-sm text-destructive-foreground" data-testid="{testId}-audio-number-error">
        {$t('editor.audio.bad_number')}
      </p>
    {:else if audioRangeInvalid}
      <p role="alert" class="text-sm text-destructive-foreground" data-testid="{testId}-audio-range-error">
        {$t('editor.audio.bad_range')}
      </p>
    {/if}
    <div class="flex items-center gap-2">
      <Checkbox
        testId="{testId}-audio-loop"
        checked={audioLoop}
        onCheckedChange={(checked) => (audioLoop = checked)}
        label={$t('editor.audio.loop')}
      />
      <span class="text-sm text-foreground/80">{$t('editor.audio.loop')}</span>
    </div>
    <div class="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" size="sm" testId="{testId}-audio-cancel" onclick={() => (audioOpen = false)}>
        {$t('editor.audio.cancel')}
      </Button>
      <Button type="submit" variant="primary" size="sm" testId="{testId}-audio-submit" disabled={!audioCanInsert} loading={audioBusy}>
        {$t('editor.audio.insert')}
      </Button>
    </div>
  </form>
</Dialog>

<Dialog
  bind:open={codeOpen}
  title={$t('editor.code.open')}
  description={$t('editor.code.hint')}
  testId="{testId}-code-dialog"
>
  <form class="space-y-4" onsubmit={(event) => { event.preventDefault(); insertCode(); }}>
    <label class="block text-sm font-medium text-foreground">
      <span>{$t('editor.code.language')}</span>
      <select class="field-input mt-1.5 block w-full text-sm" bind:value={codeLanguage} data-testid="{testId}-code-language">
        <option value="">{$t('editor.code.plain')}</option>
        {#each codeLanguages as [value, name] (value)}<option {value}>{name}</option>{/each}
        {#if codeLanguage && !codeLanguages.some(([value]) => value === codeLanguage)}
          <option value={codeLanguage}>{codeLanguage}</option>
        {/if}
      </select>
    </label>
    <label class="block text-sm font-medium text-foreground">
      <span>{$t('editor.code.text')}</span>
      <!-- svelte-ignore a11y_autofocus -->
      <textarea
        class="field-input mt-1.5 block w-full resize-y font-mono text-sm"
        rows="8"
        wrap="off"
        spellcheck="false"
        autofocus
        bind:value={codeText}
        onkeydown={handleTextareaTab}
        data-testid="{testId}-code-text"
      ></textarea>
    </label>
    <div class="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" onclick={() => (codeOpen = false)}>{$t('common.cancel')}</Button>
      <Button type="submit" variant="primary" disabled={!codeText.trim()} testId="{testId}-code-submit">
        {$t('editor.code.insert')}
      </Button>
    </div>
  </form>
</Dialog>

<Dialog
  bind:open={markdownOpen}
  title={$t('editor.markdown_block.open')}
  description={$t('editor.markdown_block.hint')}
  size="lg"
  class="max-w-3xl"
  testId="{testId}-markdown-dialog"
>
  <form class="space-y-4" onsubmit={(event) => { event.preventDefault(); insertMarkdown(); }}>
    <div class="grid gap-4 sm:grid-cols-2">
      <label class="block min-w-0 text-sm font-medium text-foreground">
        <span>{$t('editor.markdown_block.source')}</span>
        <!-- svelte-ignore a11y_autofocus -->
        <textarea
          class="field-input mt-1.5 block h-56 w-full resize-y font-mono text-sm"
          spellcheck="false"
          autofocus
          bind:value={markdownText}
          onkeydown={handleTextareaTab}
          data-testid="{testId}-markdown-text"
        ></textarea>
      </label>
      <div class="min-w-0">
        <p class="text-sm font-medium text-foreground">{$t('editor.markdown_block.preview')}</p>
        <div class="mt-1.5 h-56 overflow-auto rounded-md border border-border p-3">
          {#if markdownReady && markdownResult}
            <CardFrame
              html={markdownResult.html}
              css={NOTE_PREVIEW_CSS}
              bodyClass="card"
              side="markdown"
              {mediaBase}
              title={$t('editor.markdown_block.preview')}
            />
          {:else if markdownError}
            <div class="flex flex-wrap items-center gap-2">
              <p role="alert" class="text-sm text-destructive-foreground">{$t('editor.markdown_block.failed')}</p>
              <Button type="button" variant="outline" size="sm" onclick={() => (markdownRetry += 1)}>{$t('common.retry')}</Button>
            </div>
          {:else}
            <p role="status" class="text-sm text-muted-foreground">
              {$t(!markdownText.trim() ? 'editor.markdown_block.empty' : markdownResult?.source === markdownText ? 'editor.markdown_block.no_output' : 'common.loading')}
            </p>
          {/if}
        </div>
      </div>
    </div>
    <div class="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" onclick={() => (markdownOpen = false)}>{$t('common.cancel')}</Button>
      <Button type="submit" variant="primary" disabled={!ready || !markdownReady} testId="{testId}-markdown-submit">
        {$t(editingMarkdown ? 'editor.markdown_block.replace' : 'editor.markdown_block.insert')}
      </Button>
    </div>
  </form>
</Dialog>

<Dialog
  bind:open={rubyOpen}
  title={$t('editor.ruby.open', { field: label })}
  description={$t('editor.ruby.hint')}
  testId="{testId}-ruby-dialog"
>
  <form class="space-y-4" onsubmit={(event) => { event.preventDefault(); insertRuby(); }}>
    <div class="grid grid-cols-2 gap-3">
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.ruby.base')}</span>
        <input class="field-input mt-1.5 block w-full text-sm" data-testid="{testId}-ruby-base" bind:value={rubyBase} />
      </label>
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.ruby.reading')}</span>
        <!-- svelte-ignore a11y_autofocus -->
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-ruby-reading"
          spellcheck="false"
          autofocus
          bind:value={rubyReading}
        />
      </label>
    </div>
    <div class="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" size="sm" testId="{testId}-ruby-cancel" onclick={() => (rubyOpen = false)}>
        {$t('editor.audio.cancel')}
      </Button>
      <Button type="submit" variant="primary" size="sm" testId="{testId}-ruby-submit" disabled={!rubyCanInsert}>
        {$t('editor.audio.insert')}
      </Button>
    </div>
  </form>
</Dialog>

<Dialog
  bind:open={ttsOpen}
  title={$t('editor.tts.open', { field: label })}
  description={$t('editor.tts.hint')}
  testId="{testId}-tts-dialog"
>
  <form class="space-y-4" onsubmit={(event) => { event.preventDefault(); insertTts(); }}>
    <label class="block text-sm font-medium text-foreground">
      <span>{$t('editor.tts.text')}</span>
      <input class="field-input mt-1.5 block w-full text-sm" data-testid="{testId}-tts-text" bind:value={ttsText} />
    </label>
    <div class="grid grid-cols-2 gap-3">
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.tts.lang')}</span>
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-tts-lang"
          list="{testId}-tts-langs"
          placeholder="ja_JP"
          spellcheck="false"
          aria-invalid={ttsLangInvalid}
          bind:value={ttsLang}
        />
        <datalist id="{testId}-tts-langs">
          {#each TTS_LANGS as code (code)}<option value={code}></option>{/each}
        </datalist>
      </label>
      <label class="block text-sm font-medium text-foreground">
        <span>{$t('editor.tts.speed')}</span>
        <input
          class="field-input mt-1.5 block w-full text-sm"
          data-testid="{testId}-tts-speed"
          inputmode="decimal"
          placeholder="1.0"
          spellcheck="false"
          aria-invalid={ttsSpeedInvalid}
          bind:value={ttsSpeed}
        />
      </label>
    </div>
    {#if ttsLangInvalid}
      <p role="alert" class="text-sm text-destructive-foreground" data-testid="{testId}-tts-lang-error">{$t('editor.tts.bad_lang')}</p>
    {:else if ttsSpeedInvalid}
      <p role="alert" class="text-sm text-destructive-foreground" data-testid="{testId}-tts-speed-error">{$t('editor.tts.bad_speed')}</p>
    {/if}
    <div class="flex items-center gap-2">
      <Checkbox
        testId="{testId}-tts-visible"
        checked={ttsVisible}
        onCheckedChange={(checked) => (ttsVisible = checked)}
        label={$t('editor.tts.visible')}
      />
      <span class="text-sm text-foreground/80">{$t('editor.tts.visible')}</span>
    </div>
    <div class="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" size="sm" testId="{testId}-tts-cancel" onclick={() => (ttsOpen = false)}>
        {$t('editor.audio.cancel')}
      </Button>
      <Button type="submit" variant="primary" size="sm" testId="{testId}-tts-submit" disabled={!ttsCanInsert}>
        {$t('editor.audio.insert')}
      </Button>
    </div>
  </form>
</Dialog>

{#if pickMedia}
  <MediaPicker bind:open={pickerOpen} deckId={mediaDeckId} onchoose={chooseFromLibrary} testId="{testId}-media-picker" />
{/if}

<style>
  .block-field-shell {
    margin-top: .375rem;
    min-width: 0;
    overflow: hidden;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--background);
  }
  .block-field-shell:focus-within {
    border-color: var(--input);
  }
</style>
