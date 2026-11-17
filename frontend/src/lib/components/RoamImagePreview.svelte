<script lang="ts">
  import { Minus, Plus, RotateCcw } from '@lucide/svelte';
  import type { CardImage } from '../card-image';
  import { localeStore, t } from '../i18n';
  import Button from './ui/Button.svelte';
  import Dialog from './ui/Dialog.svelte';

  let { image, onClose }: { image: CardImage; onClose: () => void } = $props();
  const minZoom = 0.5;
  const maxZoom = 5;
  const zoomStep = 1.25;
  let open = $state(true);
  let zoom = $state(1);
  let x = $state(0);
  let y = $state(0);
  let drag = $state<{ id: number; x: number; y: number } | null>(null);
  let failed = $state(false);
  const zoomLabel = $derived(new Intl.NumberFormat($localeStore, { style: 'percent', maximumFractionDigits: 0 }).format(zoom));

  function changeZoom(direction: number): void {
    zoom = Math.min(maxZoom, Math.max(minZoom, zoom * (direction > 0 ? zoomStep : 1 / zoomStep)));
    if (zoom <= 1) {
      x = 0;
      y = 0;
    }
  }

  function reset(): void {
    zoom = 1;
    x = 0;
    y = 0;
  }

  function wheelZoom(node: HTMLElement) {
    const wheel = (event: WheelEvent) => {
      if (!event.deltaY || failed) return;
      event.preventDefault();
      changeZoom(-event.deltaY);
    };
    node.addEventListener('wheel', wheel, { passive: false });
    return { destroy: () => node.removeEventListener('wheel', wheel) };
  }

  function startDrag(event: PointerEvent & { currentTarget: HTMLDivElement }): void {
    if (event.button !== 0 || zoom <= 1 || drag || failed) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    drag = { id: event.pointerId, x: event.clientX - x, y: event.clientY - y };
  }

  function moveDrag(event: PointerEvent): void {
    if (drag?.id !== event.pointerId) return;
    x = event.clientX - drag.x;
    y = event.clientY - drag.y;
  }

  function endDrag(event: PointerEvent): void {
    if (drag?.id === event.pointerId) drag = null;
  }
</script>

<Dialog bind:open title={$t('roam.image.title')} class="max-w-5xl" testId="roam-image-viewer"
  onOpenChange={(value) => { if (!value) onClose(); }}>
  <div
    class="relative flex h-[min(66dvh,620px)] touch-none items-center justify-center overflow-hidden rounded-md border border-border bg-muted {zoom > 1 && !failed ? (drag ? 'cursor-grabbing' : 'cursor-grab') : ''}"
    role="region"
    aria-label={$t('roam.image.title')}
    data-testid="roam-image-stage"
    use:wheelZoom
    onpointerdown={startDrag}
    onpointermove={moveDrag}
    onpointerup={endDrag}
    onpointercancel={endDrag}
    onlostpointercapture={endDrag}
  >
    {#if failed}
      <p role="alert" class="px-4 text-sm text-destructive-foreground">{$t('roam.image.failed')}</p>
    {:else}
      <img
        src={image.src}
        alt={image.alt || $t('roam.image.title')}
        referrerpolicy="no-referrer"
        draggable="false"
        class="max-h-full max-w-full select-none object-contain"
        style:transform={`translate(${x}px, ${y}px) scale(${zoom})`}
        onerror={() => (failed = true)}
      />
    {/if}
  </div>
  <div class="mt-3 flex flex-wrap items-center justify-center gap-2">
    <Button variant="outline" size="sm" label={$t('roam.image.zoom_out')} title={$t('roam.image.zoom_out')}
      disabled={failed || zoom <= minZoom} onclick={() => changeZoom(-1)} testId="roam-image-zoom-out">
      <Minus class="size-4" aria-hidden="true" />
    </Button>
    <span class="min-w-14 text-center text-sm tabular-nums" aria-live="polite" data-testid="roam-image-zoom-level">{zoomLabel}</span>
    <Button variant="outline" size="sm" label={$t('roam.image.zoom_in')} title={$t('roam.image.zoom_in')}
      disabled={failed || zoom >= maxZoom} onclick={() => changeZoom(1)} testId="roam-image-zoom-in">
      <Plus class="size-4" aria-hidden="true" />
    </Button>
    <Button variant="outline" size="sm" label={$t('roam.image.reset')} title={$t('roam.image.reset')} onclick={reset} disabled={failed}>
      <RotateCcw class="size-4" aria-hidden="true" />
    </Button>
    <Button variant="ghost" size="sm" onclick={onClose}>{$t('roam.image.close')}</Button>
  </div>
</Dialog>
