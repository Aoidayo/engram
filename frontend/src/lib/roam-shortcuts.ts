export type RoamShortcut = 'flip' | 'previous' | 'next' | 'edit';

export function roamShortcut(key: string): RoamShortcut | null {
  if (key === ' ') return 'flip';
  if (key === 'ArrowLeft') return 'previous';
  if (key === 'ArrowRight') return 'next';
  return key.toLowerCase() === 'e' ? 'edit' : null;
}

/** Leave text entry, selection and native control activation to the focused element. */
export function roamShortcutForEvent(event: KeyboardEvent, target = event.target): RoamShortcut | null {
  if (event.defaultPrevented || event.isComposing || event.keyCode === 229
    || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return null;
  const action = roamShortcut(event.key);
  if (!action || !(target instanceof Element)) return action;
  if ((target instanceof HTMLElement && target.isContentEditable) || target.closest(
    'input, textarea, select, audio[controls], video[controls], [role="textbox"], [role="combobox"], [role="listbox"], [role="option"], [role="menu"], [role="dialog"]',
  )) return null;
  if (action === 'flip' && target.closest(
    'button, a[href], summary, [role="button"], [role="checkbox"], [role="radio"], [role="switch"]',
  )) return null;
  return action;
}
