export interface TextEdit {
  value: string;
  start: number;
  end: number;
}

const indent = '    ';

export function replaceText(value: string, start: number, end: number, text: string): TextEdit {
  const caret = start + text.length;
  return { value: value.slice(0, start) + text + value.slice(end), start: caret, end: caret };
}

/** Indent at the caret, or move every selected line; a selection ending at a new line does not include that line. */
export function indentText(value: string, start: number, end: number, outdent: boolean): TextEdit {
  if (!outdent && start === end) return replaceText(value, start, end, indent);
  const first = start > 0 ? value.lastIndexOf('\n', start - 1) + 1 : 0;
  const edits: Array<{ at: number; remove: number; add: string }> = [];
  for (let at = first; ; ) {
    if (outdent) {
      const prefix = /^(?:\t| {1,4})/.exec(value.slice(at, at + 4))?.[0];
      if (prefix) edits.push({ at, remove: prefix.length, add: '' });
    } else {
      edits.push({ at, remove: 0, add: indent });
    }
    const newline = value.indexOf('\n', at);
    if (newline < 0 || newline + 1 >= end) break;
    at = newline + 1;
  }

  let next = '';
  let from = 0;
  for (const { at, remove, add } of edits) {
    next += value.slice(from, at) + add;
    from = at + remove;
  }
  function move(position: number): number {
    let offset = 0;
    for (const { at, remove, add } of edits) {
      if (position < at) break;
      if (position < at + remove) return at + offset + add.length;
      offset += add.length - remove;
    }
    return position + offset;
  }
  return { value: next + value.slice(from), start: move(start), end: move(end) };
}

export function isIndentKey(event: KeyboardEvent): boolean {
  return event.key === 'Tab' && !event.isComposing && !event.altKey && !event.ctrlKey && !event.metaKey;
}

/** Apply an indentation edit without moving keyboard focus out of a multiline input. */
export function handleTextareaTab(event: KeyboardEvent): void {
  if (!isIndentKey(event) || event.defaultPrevented) return;
  const field = event.currentTarget as HTMLTextAreaElement;
  if (field.readOnly || field.disabled) return;
  event.preventDefault();
  const direction = field.selectionDirection;
  const result = indentText(field.value, field.selectionStart, field.selectionEnd, event.shiftKey);
  if (result.value !== field.value) {
    field.setRangeText(result.value, 0, field.value.length);
    field.setSelectionRange(result.start, result.end, direction);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  }
}
