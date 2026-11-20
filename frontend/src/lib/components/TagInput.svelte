<script lang="ts">
  import { tick } from 'svelte';
  import { apiClient } from '../api';
  import { t } from '../i18n';

  let {
    deckId,
    value = $bindable(),
    browse = false,
    disabled = false,
    testId = 'note-tags-editor',
  }: { deckId: string; value: string; browse?: boolean; disabled?: boolean; testId?: string } = $props();
  const id = $props.id();
  let input: HTMLInputElement;
  let choices = $state<string[]>([]);
  let focused = $state(false);
  let dismissed = $state(false);
  let caret = $state(0);
  let active = $state(-1);

  $effect(() => {
    const deck = deckId;
    choices = [];
    if (!deck) return;
    let current = true;
    void apiClient.getDeckTags(deck).then(({ tags }) => {
      if (current) choices = tags.map(({ tag }) => tag);
    }).catch(() => { /* Suggestions must not block editing. */ });
    return () => { current = false; };
  });

  const start = $derived(caret > 0 ? value.lastIndexOf(',', caret - 1) + 1 : 0);
  const end = $derived(value.indexOf(',', caret) === -1 ? value.length : value.indexOf(',', caret));
  const token = $derived(value.slice(start, end).trim().toLowerCase());

  const suggestions = $derived.by(() => {
    if (!token && !browse) return [];
    const existing = new Set((value.slice(0, start) + value.slice(end)).split(',').map((tag) => tag.trim().toLowerCase()));
    const matches = choices.filter((tag) => {
      const path = tag.toLowerCase();
      return (browse || path !== token) && path.includes(token) && !existing.has(path) && !tag.includes(',');
    });
    return matches.sort((a, b) => Number(b.toLowerCase().startsWith(token)) - Number(a.toLowerCase().startsWith(token))).slice(0, 8);
  });
  const open = $derived(!disabled && (browse || focused) && !dismissed && suggestions.length > 0);

  function updateCaret() {
    const position = input.selectionStart ?? value.length;
    if (position !== caret) active = -1;
    caret = position;
  }

  async function choose(tag: string) {
    const prefix = value.slice(0, start) + (start === 0 ? '' : ' ');
    const suffix = value.slice(end);
    const next = prefix + tag + (browse && !suffix ? ', ' : '');
    value = next + suffix;
    active = -1;
    dismissed = !browse || !!suffix;
    await tick();
    input.focus();
    input.setSelectionRange(next.length, next.length);
    updateCaret();
  }

  function keydown(event: KeyboardEvent) {
    if (!open || event.isComposing) return;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      const step = event.key === 'ArrowDown' ? 1 : -1;
      active = active < 0 ? (step > 0 ? 0 : suggestions.length - 1) : (active + step + suggestions.length) % suggestions.length;
      input.ownerDocument.getElementById(`${id}-tag-${active}`)?.scrollIntoView({ block: 'nearest' });
    } else if (event.key === 'Enter' && active >= 0 && suggestions[active]) {
      event.preventDefault();
      void choose(suggestions[active]!);
    } else if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      dismissed = true;
    }
  }
</script>

<div class="relative">
  <label for={`${id}-tags`} class="block text-sm font-medium text-foreground">{$t('note_edit.tags')}</label>
  <input
    id={`${id}-tags`}
    data-testid={testId}
    {disabled}
    placeholder={browse ? $t('notes.bulk_tag_placeholder') : undefined}
    class="field-input mt-1.5 w-full text-sm"
    bind:this={input}
    bind:value
    autocomplete="off"
    role="combobox"
    aria-autocomplete="list"
    aria-expanded={open}
    aria-controls={open ? `${id}-suggestions` : undefined}
    aria-activedescendant={open && active >= 0 && suggestions[active] ? `${id}-tag-${active}` : undefined}
    aria-describedby={`${id}-hint`}
    onfocus={() => { focused = true; dismissed = false; updateCaret(); }}
    onblur={() => { focused = false; active = -1; }}
    oninput={() => { dismissed = false; active = -1; updateCaret(); }}
    onselect={updateCaret}
    onclick={updateCaret}
    onkeyup={updateCaret}
    onkeydown={keydown}
  />
  <p id={`${id}-hint`} class="mt-1 text-xs text-muted-foreground">{$t('tags.path_hint')}</p>
  {#if open}
    <div id={`${id}-suggestions`} role="listbox" aria-label={$t('tags.suggestions')} class="mt-1 overflow-auto rounded-md border bg-popover p-1 text-popover-foreground {browse ? 'max-h-36' : 'absolute inset-x-0 z-20 max-h-52 shadow-md'}">
      {#each suggestions as path, index (path)}
        <button
          type="button"
          tabindex="-1"
          role="option"
          id={`${id}-tag-${index}`}
          aria-selected={active === index}
          class="block w-full rounded px-2 py-1.5 text-start text-sm wrap-anywhere hover:bg-muted aria-selected:bg-muted"
          onpointerdown={(event) => event.preventDefault()}
          onclick={() => void choose(path)}
        >{path.split('::').join(' › ')}</button>
      {/each}
    </div>
  {/if}
</div>
