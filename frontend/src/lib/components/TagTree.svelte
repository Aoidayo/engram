<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { ChevronDown, ChevronRight, GripVertical } from '@lucide/svelte';
  import type { DeckTag } from '../api';
  import { t } from '../i18n';
  import { authStore } from '../auth';
  import { readTagOrder, tagOrderStorageKey } from '../tag-order';
  import { moveNoteInList, type NotePlacement } from '../note-order';
  import Checkbox from './ui/Checkbox.svelte';

  let { deckId, tags, selected, onchange, max, single = false, testId }: {
    deckId: string;
    tags: DeckTag[];
    selected: string[];
    onchange: (next: string[]) => void;
    max?: number;
    single?: boolean;
    testId?: string;
  } = $props();

  function ancestorPaths(path: string): string[] {
    const parts = path.split('::');
    return parts.slice(0, -1).map((_, index) => parts.slice(0, index + 1).join('::'));
  }

  // Reopening a picker should make a previously selected descendant visible.
  let expanded = $state<string[]>(untrack(() => [...new Set(selected.flatMap(ancestorPaths))]));
  const storageKey = $derived(tagOrderStorageKey($authStore.user?.id, deckId));
  let saved = $state<string[]>([]);
  let saveFailed = $state(false);
  let dragging = $state<string | null>(null);
  let marker = $state<{ tag: string; placement: NotePlacement } | null>(null);
  let announcement = $state<{ tag: string; position: number; total: number } | null>(null);

  $effect(() => {
    const key = storageKey;
    saved = readTagOrder(key);
    saveFailed = false;
    resetDrag();
    function onStorage(event: StorageEvent) {
      if (event.key === key || event.key === null) saved = readTagOrder(key);
    }
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  });

  const ranks = $derived(new Map(saved.map((tag, index) => [tag, index])));
  const entries = $derived.by(() => {
    const known = new Set(tags.map(({ tag }) => tag));
    return tags.map((item) => {
      const ancestors = ancestorPaths(item.tag).filter((path) => known.has(path));
      return { ...item, id: item.tag, ancestors, parent: ancestors.at(-1), name: item.tag.split('::').at(-1) || item.tag };
    });
  });
  const byPath = $derived(new Map(entries.map((item) => [item.tag, item])));
  const groups = $derived.by(() => {
    const grouped = new Map<string | undefined, typeof entries>();
    for (const item of entries) {
      const group = grouped.get(item.parent) ?? [];
      group.push(item);
      grouped.set(item.parent, group);
    }
    for (const group of grouped.values()) {
      group.sort((a, b) => (ranks.get(a.tag) ?? saved.length) - (ranks.get(b.tag) ?? saved.length));
    }
    return grouped;
  });

  // Keep each expanded branch together even when its parent is reordered.
  const rows = $derived.by(() => {
    const result: Array<(typeof entries)[number] & { hasChildren: boolean }> = [];
    const stack = [...(groups.get(undefined) ?? [])].reverse();
    while (stack.length) {
      const item = stack.pop()!;
      const children = groups.get(item.tag) ?? [];
      result.push({ ...item, hasChildren: children.length > 0 });
      if (expanded.includes(item.tag)) {
        for (let i = children.length - 1; i >= 0; i--) stack.push(children[i]!);
      }
    }
    return result;
  });

  function siblingMove(source: string, target: string, placement: NotePlacement) {
    const item = byPath.get(source);
    const other = byPath.get(target);
    if (!item || !other || item.parent !== other.parent) return null;
    return moveNoteInList(groups.get(item.parent) ?? [], source, target, placement);
  }

  function saveMove(source: string, target: string, placement: NotePlacement) {
    const ordered = siblingMove(source, target, placement);
    if (!ordered || !storageKey) return false;
    const siblings = new Set(ordered.map((item) => item.tag));
    // Keep preferences in other groups; discard removed paths and append unranked tags after saved siblings.
    const next = [...saved.filter((tag) => !siblings.has(tag) && byPath.has(tag)), ...ordered.map((item) => item.tag)];
    try {
      window.localStorage.setItem(storageKey, JSON.stringify(next));
    } catch {
      saveFailed = true;
      return false;
    }
    saved = next;
    saveFailed = false;
    announcement = { tag: source, position: ordered.findIndex((item) => item.tag === source) + 1, total: ordered.length };
    return true;
  }

  function resetDrag() {
    dragging = null;
    marker = null;
  }

  function startDrag(event: DragEvent, path: string) {
    const transfer = event.dataTransfer;
    if (!transfer || !storageKey) {
      event.preventDefault();
      return;
    }
    const row = (event.currentTarget as HTMLElement).closest<HTMLElement>('[data-tag-row]');
    if (row) {
      const rect = row.getBoundingClientRect();
      transfer.setDragImage(row, event.clientX - rect.left, event.clientY - rect.top);
    }
    transfer.effectAllowed = 'move';
    transfer.setData('application/x-engram-tag', path);
    dragging = path;
    marker = null;
  }

  function placementAt(event: DragEvent): NotePlacement {
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
    return event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
  }

  function dragOver(event: DragEvent, target: string) {
    if (!dragging) return;
    const placement = placementAt(event);
    if (!siblingMove(dragging, target, placement)) {
      marker = null;
      return;
    }
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    if (marker?.tag !== target || marker.placement !== placement) marker = { tag: target, placement };
  }

  function dragLeave(event: DragEvent, target: string) {
    const row = event.currentTarget as HTMLElement;
    if (marker?.tag === target && !(event.relatedTarget instanceof Node && row.contains(event.relatedTarget))) marker = null;
  }

  function drop(event: DragEvent, target: string) {
    if (!dragging) return;
    event.preventDefault();
    const source = dragging;
    resetDrag();
    saveMove(source, target, placementAt(event));
  }

  async function keyboardMove(event: KeyboardEvent, path: string) {
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
    event.preventDefault();
    const item = byPath.get(path);
    if (!item) return;
    const siblings = groups.get(item.parent) ?? [];
    const up = event.key === 'ArrowUp';
    const target = siblings[siblings.findIndex((entry) => entry.tag === path) + (up ? -1 : 1)];
    const handle = event.currentTarget as HTMLElement;
    if (target && saveMove(path, target.tag, up ? 'before' : 'after')) {
      await tick();
      handle.focus();
    }
  }

  function toggle(path: string) {
    expanded = expanded.includes(path) ? expanded.filter((item) => item !== path) : [...expanded, path];
  }
</script>

{#if storageKey && [...groups.values()].some((siblings) => siblings.length > 1)}
  <p class="mb-2 text-xs text-muted-foreground">{$t('tags.sort_hint')}</p>
{/if}
{#if saveFailed}<p role="alert" class="mb-2 text-xs text-destructive-foreground">{$t('tags.sort_error')}</p>{/if}
<p aria-live="polite" class="sr-only">
  {#if announcement}{$t('tags.sort_moved', announcement)}{/if}
</p>
<div class="max-h-72 space-y-0.5 overflow-y-auto text-sm" data-testid={testId}>
  {#each rows as item (item.tag)}
    <div
      role="group"
      data-tag-row={item.tag}
      data-dragging={dragging === item.tag ? 'true' : undefined}
      data-drop-marker={marker?.tag === item.tag ? marker.placement : undefined}
      class="relative flex min-h-8 items-center gap-1 rounded hover:bg-muted/60 data-[dragging=true]:opacity-45 data-[drop-marker]:bg-brand-soft/65"
      style:padding-inline-start={`${Math.min(8, item.ancestors.length) * 0.9}rem`}
      ondragover={(event) => dragOver(event, item.tag)}
      ondragleave={(event) => dragLeave(event, item.tag)}
      ondrop={(event) => drop(event, item.tag)}
    >
      {#if storageKey && (groups.get(item.parent)?.length ?? 0) > 1}
        <button
          type="button"
          draggable="true"
          aria-label={$t('tags.sort_handle', { tag: item.tag })}
          title={$t('tags.sort_hint')}
          class="grid size-7 shrink-0 cursor-grab place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring active:cursor-grabbing"
          ondragstart={(event) => startDrag(event, item.tag)}
          ondragend={resetDrag}
          onkeydown={(event) => void keyboardMove(event, item.tag)}
        ><GripVertical class="size-4" aria-hidden="true" /></button>
      {:else}
        <span class="size-7 shrink-0" aria-hidden="true"></span>
      {/if}
      {#if marker?.tag === item.tag}
        <span aria-hidden="true" class="pointer-events-none absolute z-10 h-0.5 rounded-full bg-primary {marker.placement === 'before' ? 'top-0' : 'bottom-0'}"
          style:inset-inline-start={`${Math.min(8, item.ancestors.length) * 0.9}rem`} style:inset-inline-end="0"></span>
      {/if}
      {#if item.hasChildren}
        <button
          type="button"
          class="grid size-7 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
          aria-label={$t(expanded.includes(item.tag) ? 'tags.collapse' : 'tags.expand', { tag: item.tag })}
          aria-expanded={expanded.includes(item.tag)}
          onclick={() => toggle(item.tag)}
        >
          {#if expanded.includes(item.tag)}<ChevronDown class="size-4" />{:else}<ChevronRight class="size-4" />{/if}
        </button>
      {:else}
        <span class="size-7 shrink-0" aria-hidden="true"></span>
      {/if}
      <label class="flex min-w-0 flex-1 cursor-pointer items-center gap-2 py-1 pr-1" title={item.tag}>
        <Checkbox
          label={item.tag}
          checked={selected.includes(item.tag)}
          disabled={!single && max !== undefined && selected.length >= max && !selected.includes(item.tag)}
          onCheckedChange={(on) => onchange(on
            ? (single ? [item.tag] : [...selected, item.tag])
            : selected.filter((tag) => tag !== item.tag))}
        />
        <span class="min-w-0 flex-1 truncate">{item.name}</span>
        <span class="shrink-0 text-xs text-muted-foreground">{$t('deck.tag_roam.notes', { count: item.notes })}</span>
      </label>
    </div>
  {/each}
</div>
