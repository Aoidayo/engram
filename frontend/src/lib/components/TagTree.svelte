<script lang="ts">
  import { untrack } from 'svelte';
  import { ChevronDown, ChevronRight } from '@lucide/svelte';
  import type { DeckTag } from '../api';
  import { t } from '../i18n';
  import Checkbox from './ui/Checkbox.svelte';

  let { tags, selected, onchange, max, single = false, testId }: {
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
  const entries = $derived.by(() => {
    const known = new Set(tags.map(({ tag }) => tag));
    return tags.map((item) => {
      const ancestors = ancestorPaths(item.tag).filter((path) => known.has(path));
      return { ...item, ancestors, parent: ancestors.at(-1), name: item.tag.split('::').at(-1) || item.tag };
    });
  });
  const groups = $derived.by(() => {
    const grouped = new Map<string | undefined, typeof entries>();
    for (const item of entries) {
      const group = grouped.get(item.parent) ?? [];
      group.push(item);
      grouped.set(item.parent, group);
    }
    return grouped;
  });

  // Keep expanded descendants grouped directly beneath their parent.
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

  function toggle(path: string) {
    expanded = expanded.includes(path) ? expanded.filter((item) => item !== path) : [...expanded, path];
  }
</script>

<div class="max-h-72 space-y-0.5 overflow-y-auto text-sm" data-testid={testId}>
  {#each rows as item (item.tag)}
    <div data-tag-row={item.tag} class="flex min-h-8 items-center gap-1 rounded hover:bg-muted/60" style:padding-inline-start={`${Math.min(8, item.ancestors.length) * 0.9}rem`}>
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
