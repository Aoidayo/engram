export type RoamDrag = { phase: 'start' | 'move' | 'end' | 'cancel'; delta: number };

export interface RoamDragOptions {
  /** Enable touch only on surfaces that reserve a horizontal gesture. */
  allowTouch?: boolean;
  /** Whether a pointer down on this element may start a drag. */
  allowStart?: (target: Element, event: PointerEvent) => boolean;
}

// The parent page and sandbox use the same gesture rules. Screen coordinates
// stay stable when the parent moves the entire card, including its iframe.
export function trackRoamDrag(root: HTMLElement, enabled: () => boolean, report: (message: RoamDrag) => void, options: RoamDragOptions = {}) {
  const doc = root.ownerDocument;
  const win = doc.defaultView!;
  let pointer: { id: number; target: Element; x: number; y: number; active: boolean } | undefined;
  let suppressClick = false;

  function finish(phase: 'end' | 'cancel', delta = 0) {
    const current = pointer;
    pointer = undefined;
    if (!current?.active) return;
    delete root.dataset.roamDragging;
    if (current.target.hasPointerCapture?.(current.id)) current.target.releasePointerCapture(current.id);
    suppressClick = true;
    report({ phase, delta });
  }

  function resetClick() { suppressClick = false; }

  function down(event: PointerEvent) {
    if (pointer || !enabled() || !event.isTrusted || event.defaultPrevented || !event.isPrimary || (event.pointerType !== 'mouse' && !(options.allowTouch && event.pointerType === 'touch')) || event.button !== 0 ||
      event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
    const target = event.target;
    if (!(target instanceof Element)) return;
    const directHandle = target.closest('[data-roam-drag-handle]');
    const control = target.closest(
      'a[href], button, input, textarea, select, label, summary, [contenteditable], [role="button"], [role="textbox"], [role="checkbox"], [role="radio"], [role="slider"], [draggable="true"]',
    );
    // A page-turn rail is itself a button and may start dragging. Controls inside another
    // drag region (for example the Edit button in the card header) keep their normal action.
    if (control && control !== directHandle) return;
    if (target instanceof HTMLElement && target.isContentEditable) return;
    // Content inside the ordinary body keeps its own selection/scroll behaviour. Decorative
    // SVG/picture descendants inside an explicit drag button are allowed through above.
    if (!directHandle && target.closest('pre, code, table, [data-card-table-scroll], img, svg, canvas, video, audio, iframe')) return;
    if (options.allowStart && !options.allowStart(target, event)) return;
    pointer = { id: event.pointerId, target, x: event.screenX, y: event.screenY, active: false };
  }

  function move(event: PointerEvent) {
    if (!pointer || !event.isTrusted || event.pointerId !== pointer.id) return;
    if (!enabled() || (event.pointerType === 'mouse' && !(event.buttons & 1))) { finish('cancel'); return; }
    const dx = event.screenX - pointer.x;
    const dy = event.screenY - pointer.y;
    if (!pointer.active) {
      if (Math.abs(dx) < 10 && Math.abs(dy) < 10) return;
      if (Math.abs(dx) < Math.abs(dy) * 1.3) { pointer = undefined; return; }
      pointer.active = true;
      pointer.target.setPointerCapture?.(pointer.id);
      root.dataset.roamDragging = 'true';
      doc.getSelection()?.removeAllRanges();
      report({ phase: 'start', delta: dx });
    } else {
      report({ phase: 'move', delta: dx });
    }
    event.preventDefault();
  }

  function up(event: PointerEvent) {
    if (!pointer || !event.isTrusted || event.pointerId !== pointer.id) return;
    finish('end', event.screenX - pointer.x);
  }

  function cancel() { finish('cancel'); }
  function lost(event: PointerEvent) {
    if (event.pointerId === pointer?.id) cancel();
  }
  function click(event: MouseEvent) {
    if (!suppressClick) return;
    suppressClick = false;
    event.preventDefault();
    event.stopImmediatePropagation();
  }

  root.addEventListener('pointerdown', down);
  doc.addEventListener('pointerdown', resetClick, true);
  doc.addEventListener('pointermove', move, true);
  doc.addEventListener('pointerup', up, true);
  doc.addEventListener('pointercancel', lost, true);
  doc.addEventListener('lostpointercapture', lost, true);
  doc.addEventListener('click', click, true);
  win.addEventListener('blur', cancel);
  return {
    cancel,
    destroy() {
      cancel();
      root.removeEventListener('pointerdown', down);
      doc.removeEventListener('pointerdown', resetClick, true);
      doc.removeEventListener('pointermove', move, true);
      doc.removeEventListener('pointerup', up, true);
      doc.removeEventListener('pointercancel', lost, true);
      doc.removeEventListener('lostpointercapture', lost, true);
      doc.removeEventListener('click', click, true);
      win.removeEventListener('blur', cancel);
    },
  };
}
