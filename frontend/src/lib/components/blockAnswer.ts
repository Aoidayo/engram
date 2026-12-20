import type { NoteTypeField, NoteTypeAnswerSpec } from '../api/types';

export function decodeLines(html: string) {
  return html
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/&gt;/g, '>')
    .replace(/&lt;/g, '<')
    .replace(/&amp;/g, '&');
}
export function encodeLines(text: string) {
  return text
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replace(/\r?\n/g, '<br>');
}
export function choiceValues(rows: { text: string; correct: boolean }[]) {
  const options = rows.filter((r) => r.text.trim());
  return {
    options: encodeLines(options.map((r) => r.text).join('\n')),
    answer: options.flatMap((r, i) => (r.correct ? [i] : [])).join('<br>'),
  };
}

export function answerRoles(
  spec: NoteTypeAnswerSpec | null | undefined,
  defs: NoteTypeField[],
  values: Record<string, unknown>,
  formats: Record<string, unknown>,
) {
  const roles = new Map<string, string>();
  if (!spec?.bindings) return roles;
  const allowed: Record<string, string[]> = {
    text: ['answer', 'accept', 'ignore_case', 'ignore_whitespace', 'regex'],
    numeric: ['value', 'unit', 'tolerance_absolute', 'tolerance_relative'],
    choice_single: ['options', 'answer'],
    choice_multi: ['options', 'answers'],
    true_false: ['answer'],
    list: ['items', 'ordered'],
  };
  for (const role of allowed[spec.control] ?? []) {
    const id = spec.bindings[role];
    const f = defs.find((d) => d.id === id) ?? defs.find((d) => d.name === id);
    if (!f || formats[f.id]) continue;
    const raw = String(values[f.name] ?? '');
    if (encodeLines(decodeLines(raw)) !== raw) continue;
    if (['ordered', 'ignore_case', 'ignore_whitespace'].includes(role) || spec.control === 'true_false') {
      if (!['', 'true', 'false'].includes(raw)) continue;
      roles.set(f.name, 'bool');
    } else roles.set(f.name, role);
  }
  if (spec.control.startsWith('choice_')) {
    const names = Object.fromEntries([...roles].map(([name, role]) => [role, name]));
    const key = names.answer ?? names.answers;
    if (!names.options || !key) return new Map<string, string>();
    const opts = decodeLines(String(values[names.options] ?? '')).split('\n');
    const ids = decodeLines(String(values[key] ?? '')).split('\n');
    if (
      (opts.length > 1 && opts.some((x) => !x.trim())) ||
      (names.answer && ids.length > 1) ||
      ids.some((i) => i !== '' && (!/^\d+$/.test(i) || Number(i) >= opts.length))
    )
      return new Map<string, string>();
  }
  return roles;
}
