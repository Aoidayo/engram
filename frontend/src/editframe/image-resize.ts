const corners = ['nw', 'ne', 'sw', 'se'] as const;
const MIN_WIDTH = 16;

type Drag = {
  id: number;
  image: HTMLImageElement;
  handle: HTMLButtonElement;
  originalStyle: string | null;
  x: number;
  y: number;
  width: number;
  ratio: number;
  dx: number;
  dy: number;
  changed: boolean;
};

/** Keep selection and handles outside the contenteditable: only the image's size is saved. */
export function createImageResize(root: HTMLElement, surface: HTMLElement, onCommit: () => void) {
  const doc = root.ownerDocument;
  const win = doc.defaultView!;
  const overlay = doc.createElement('div');
  overlay.className = 'edit-image-resize';
  overlay.hidden = true;
  surface.append(overlay);
  let image: HTMLImageElement | null = null;
  let drag: Drag | null = null;

  function refresh(): void {
    const rect = image?.getBoundingClientRect();
    if (!image || !root.contains(image) || !rect?.width || !rect.height) {
      overlay.hidden = true;
      return;
    }
    const bounds = surface.getBoundingClientRect();
    overlay.style.left = `${rect.left - bounds.left}px`;
    overlay.style.top = `${rect.top - bounds.top}px`;
    overlay.style.width = `${rect.width}px`;
    overlay.style.height = `${rect.height}px`;
    overlay.hidden = false;
  }

  function resize(target: HTMLImageElement, width: number): void {
    const style = win.getComputedStyle(root);
    const available = Math.floor(root.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight));
    const nextWidth = Math.max(MIN_WIDTH, Math.min(available, Math.round(width)));
    target.style.width = `${nextWidth}px`;
    target.style.maxWidth = '100%';
    target.style.height = 'auto';
    refresh();
  }

  function finish(commit: boolean): void {
    const active = drag;
    if (!active) return;
    drag = null;
    if (active.handle.hasPointerCapture(active.id)) active.handle.releasePointerCapture(active.id);
    if (!active.changed || !root.contains(active.image)) return;
    if (commit) onCommit();
    else if (active.originalStyle === null) active.image.removeAttribute('style');
    else active.image.setAttribute('style', active.originalStyle);
    refresh();
  }

  function select(next: HTMLImageElement | null): void {
    finish(false);
    image = next;
    refresh();
  }

  function onPointerDown(event: PointerEvent): void {
    if (event.button !== 0 || drag) return;
    const target = event.target as HTMLElement | null;
    if (overlay.contains(target)) return;
    select(target?.tagName === 'IMG' && root.contains(target) ? target as HTMLImageElement : null);
  }

  function onPointerMove(event: PointerEvent): void {
    if (!drag || event.pointerId !== drag.id) return;
    const fromX = (event.clientX - drag.x) * drag.dx;
    const fromY = (event.clientY - drag.y) * drag.dy * drag.ratio;
    // Either axis can drive an aspect-locked resize, including a purely vertical drag.
    const delta = Math.abs(fromX) >= Math.abs(fromY) ? fromX : fromY;
    if (Math.abs(delta) < 1 && !drag.changed) return;
    drag.changed = true;
    resize(drag.image, drag.width + delta);
  }

  function onPointerUp(event: PointerEvent): void {
    if (event.pointerId === drag?.id) finish(true);
  }

  function onPointerCancel(event: PointerEvent): void {
    if (event.pointerId === drag?.id) finish(false);
  }

  function onKeydown(event: KeyboardEvent): void {
    if (event.key !== 'Escape' || !image) return;
    event.preventDefault();
    if (overlay.contains(doc.activeElement)) root.focus();
    select(null);
  }

  const handles = corners.map((corner) => {
    const handle = doc.createElement('button');
    handle.type = 'button';
    handle.dataset.imageResizeCorner = corner;
    handle.setAttribute('aria-label', 'Resize image');
    handle.addEventListener('pointerdown', (event) => {
      if (!image || event.button !== 0 || drag) return;
      const rect = image.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      event.preventDefault();
      handle.setPointerCapture(event.pointerId);
      drag = {
        id: event.pointerId, image, handle, originalStyle: image.getAttribute('style'),
        x: event.clientX, y: event.clientY, width: rect.width,
        ratio: image.naturalWidth && image.naturalHeight ? image.naturalWidth / image.naturalHeight : rect.width / rect.height,
        dx: corner.endsWith('w') ? -1 : 1,
        dy: corner.startsWith('n') ? -1 : 1,
        changed: false,
      };
    });
    handle.addEventListener('pointermove', onPointerMove);
    handle.addEventListener('pointerup', onPointerUp);
    handle.addEventListener('pointercancel', onPointerCancel);
    handle.addEventListener('lostpointercapture', onPointerCancel);
    handle.addEventListener('keydown', (event) => {
      if (!image || drag) return;
      const direction = event.key === 'ArrowUp' || event.key === 'ArrowRight' ? 1
        : event.key === 'ArrowDown' || event.key === 'ArrowLeft' ? -1 : 0;
      if (!direction) return;
      event.preventDefault();
      resize(image, image.getBoundingClientRect().width + 8 * direction);
      onCommit();
    });
    overlay.append(handle);
    return handle;
  });

  doc.addEventListener('pointerdown', onPointerDown);
  doc.addEventListener('keydown', onKeydown);
  root.addEventListener('load', refresh, true);
  root.addEventListener('scroll', refresh);
  win.addEventListener('resize', refresh);

  return {
    select,
    refresh,
    setLabel(label: string) {
      for (const handle of handles) handle.setAttribute('aria-label', label);
    },
    destroy() {
      select(null);
      doc.removeEventListener('pointerdown', onPointerDown);
      doc.removeEventListener('keydown', onKeydown);
      root.removeEventListener('load', refresh, true);
      root.removeEventListener('scroll', refresh);
      win.removeEventListener('resize', refresh);
      overlay.remove();
    },
  };
}
