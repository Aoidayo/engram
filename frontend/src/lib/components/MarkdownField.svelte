<script lang="ts">
  import { tick } from 'svelte';
  import type { MediaReference } from '../../editframe/runtime';
  import { t } from '../i18n';
  import { handleTextareaTab } from '../text-indent';
  import { uploadErrorKeyFor } from '../media-upload';
  import { toast } from './ui/toast';

  interface Props {
    label: string;
    testId: string;
    rtl?: boolean;
    value: string;
    onvalue: (source: string) => void;
    upload: (file: File) => Promise<MediaReference>;
  }

  let { label, testId, rtl = false, value, onvalue, upload }: Props = $props();

  let uploads = $state(0);
  let paste: { start: number; end: number; text: string } | null = null;

  function display(source: string): string {
    return source.replace(/\r\n?/g, '\n');
  }

  function sourceOffset(source: string, offset: number): number {
    let index = 0;
    for (let displayed = 0; displayed < offset; displayed++) {
      if (source[index] === '\r' && source[index + 1] === '\n') index++;
      index++;
    }
    return index;
  }

  function replace(source: string, start: number, end: number, text: string): string {
    const prefix = source.slice(0, sourceOffset(source, start));
    const suffix = source.slice(sourceOffset(source, end));
    // Separate adjacent line breaks at each splice so a pasted CR or LF does not merge with a neighbor.
    const leadingSeparator = prefix.endsWith('\r') && text.startsWith('\n') ? '\n' : '';
    const head = prefix + leadingSeparator + text;
    const trailingSeparator = head.endsWith('\r') && suffix.startsWith('\n') ? '\r' : '';
    return head + trailingSeparator + suffix;
  }

  function imageFiles(data: DataTransfer | null): File[] {
    const files = Array.from(data?.files ?? []).filter((file) => file.type.startsWith('image/'));
    if (files.length > 0) return files;
    return Array.from(data?.items ?? []).flatMap((item) => {
      const file = item.kind === 'file' && item.type.startsWith('image/') ? item.getAsFile() : null;
      return file ? [file] : [];
    });
  }

  function handlePaste(event: ClipboardEvent & { currentTarget: HTMLTextAreaElement }): void {
    const files = imageFiles(event.clipboardData);
    const textarea = event.currentTarget;
    const { selectionStart: start, selectionEnd: end } = textarea;
    if (files.length > 0) {
      event.preventDefault();
      paste = null;
      void insertImages(files, textarea, start, end);
      return;
    }
    const text = event.clipboardData?.getData('text/plain');
    paste = text ? { start, end, text } : null;
  }

  async function insertImages(files: File[], textarea: HTMLTextAreaElement, start: number, end: number): Promise<void> {
    const original = value;
    uploads++;
    try {
      const results = await Promise.allSettled(files.map(upload));
      if (!textarea.isConnected) return;
      const references: string[] = [];
      for (const result of results) {
        if (result.status === 'rejected') {
          toast.error($t(uploadErrorKeyFor(result.reason)));
        } else if (!result.value.mime.startsWith('image/')) {
          toast.error($t('media.upload.image_only'));
        } else {
          // Store the deck-scoped name, not a preview URL that expires or is tied to this session.
          references.push(`![](${result.value.name})`);
        }
      }
      if (references.length === 0) return;
      // Once the draft changes, the old range can refer to newly typed text. Insert without replacing it.
      if (value !== original) start = end = textarea.selectionEnd;
      const text = references.join('\n');
      const updated = replace(value, start, end, text);
      onvalue(updated);
      await tick();
      if (textarea.ownerDocument.activeElement === textarea && textarea.value === display(updated)) {
        textarea.setSelectionRange(start + text.length, start + text.length);
      }
    } finally {
      uploads--;
    }
  }

  function input(event: Event & { currentTarget: HTMLTextAreaElement }): void {
    const next = event.currentTarget.value;
    const before = display(value);
    const pending = paste;
    paste = null;
    // Match the browser's native insertion rather than replacing it, so paste keeps native caret and undo behavior.
    if (pending && 'inputType' in event && event.inputType === 'insertFromPaste' &&
      next === before.slice(0, pending.start) + display(pending.text) + before.slice(pending.end)) {
      onvalue(replace(value, pending.start, pending.end, pending.text));
      return;
    }
    if (next === before) return;
    if (!value.includes('\r')) {
      onvalue(next);
      return;
    }
    // Native input exposes LF only. Retain the original separators outside the changed span.
    let start = 0;
    let oldEnd = before.length;
    let newEnd = next.length;
    while (start < oldEnd && start < newEnd && before[start] === next[start]) start++;
    while (oldEnd > start && newEnd > start && before[oldEnd - 1] === next[newEnd - 1]) {
      oldEnd--;
      newEnd--;
    }
    onvalue(replace(value, start, oldEnd, next.slice(start, newEnd)));
  }
</script>

<textarea
  data-testid={testId}
  aria-label={label}
  dir={rtl ? 'rtl' : undefined}
  rows={5}
  spellcheck="false"
  value={display(value)}
  aria-busy={uploads > 0}
  onkeydown={handleTextareaTab}
  onpaste={handlePaste}
  oninput={input}
  class="field-input mt-1.5 block w-full font-mono text-sm"
></textarea>

{#if value.includes('![')}
  <p class="mt-1 text-xs text-muted-foreground">
    {$t('note_edit.markdown.image_width', { example: '![alt](image.png "width=320")' })}
  </p>
{/if}

{#if uploads > 0}
  <p role="status" class="mt-1 text-xs text-muted-foreground">{$t('media.upload.uploading')}</p>
{/if}

<style>
  @supports (field-sizing: content) {
    textarea {
      field-sizing: content;
      min-block-size: calc(5lh + 0.875rem + 2px);
      resize: none;
    }
  }
</style>
