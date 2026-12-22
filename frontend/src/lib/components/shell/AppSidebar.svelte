<script lang="ts">
  import type { Component } from 'svelte';
  import {
    RefreshCw,
    House,
    CirclePlay,
    Compass,
    ChartColumn,
    Layers,
    Image,
    Upload,
    SlidersHorizontal,
    Shield,
    Settings,
    PanelLeftClose,
    PanelLeftOpen,
  } from '@lucide/svelte';
  import { t } from '../../i18n';
  import { routeStore } from '../../router';
  import { authStore } from '../../auth';
  import { cn } from '../ui/utils';
  import AppLogo from './AppLogo.svelte';
  import UserMenu from './UserMenu.svelte';
  import { sidebarDecks } from './sidebar';

  /**
   * App main navigation (sidebar). On desktop it is persistent on the left and can collapse into an icon-only rail; on mobile it goes into a drawer,
   * with AppShell deciding where it goes; this component only provides the content.
   *
   * Navigation items are grouped by purpose (study / content / roam), and under the deck group the few decks with the most due cards are listed directly:
   * switching decks takes a single click without going back to the deck list first.
   */
  interface Props {
    collapsed?: boolean;
    /** Hide the collapse button when inside the drawer: the drawer has its own way to close. */
    inDrawer?: boolean;
    /** macOS desktop: the native title bar overlays the sidebar, so leave room for the traffic lights. */
    overlayTitlebar?: boolean;
    onToggleCollapse?: () => void;
    version?: string;
  }

  let { collapsed = false, inDrawer = false, overlayTitlebar = false, onToggleCollapse, version = '' }: Props = $props();

  interface NavItem {
    href: string;
    label: string;
    accessibleLabel?: string;
    icon: Component<{ class?: string; 'aria-hidden'?: boolean | 'true' | 'false' }>;
    active: boolean;
  }

  const path = $derived($routeStore.path);
  const isAdmin = $derived($authStore.user?.role === 'admin');
  const decks = $derived($sidebarDecks.decks);

  // Current deck: /decks/:id and its subpages (settings, sharing, note editing) all count as this deck.
  const currentDeckId = $derived.by(() => {
    const m = /^\/decks\/([^/]+)/.exec(path);
    return m ? decodeURIComponent(m[1] ?? '') : null;
  });
  const currentDeckListed = $derived(currentDeckId !== null && decks.some((d) => d.id === currentDeckId));

  const studyItems = $derived<NavItem[]>([
    { href: '/study/today', label: $t('nav.today'), accessibleLabel: $t('home.title'), icon: House, active: path === '/study/today' },
    { href: '/review', label: $t('nav.review'), icon: CirclePlay, active: path.startsWith('/review') },
    { href: '/stats', label: $t('nav.stats'), icon: ChartColumn, active: path.startsWith('/stats') },
  ]);

  // "Decks" itself is highlighted only on the deck list page, or when the current deck is not listed below, so parent and child are never highlighted together.
  const decksItem = $derived<NavItem>({
    href: '/decks',
    label: $t('nav.decks'),
    icon: Layers,
    active: path === '/decks' || (path.startsWith('/decks/') && !currentDeckListed),
  });

  const libraryItems = $derived<NavItem[]>([
    { href: '/media', label: $t('nav.media'), icon: Image, active: path.startsWith('/media') },
    { href: '/import', label: $t('sidebar.import'), icon: Upload, active: path.startsWith('/import') },
    { href: '/presets', label: $t('nav.presets'), icon: SlidersHorizontal, active: path.startsWith('/presets') },
  ]);

  const roamItems = $derived<NavItem[]>([
    { href: '/', label: $t('nav.today'), accessibleLabel: $t('roam.today_title'), icon: House, active: path === '/' },
    { href: '/roam', label: $t('nav.roam'), icon: Compass, active: path === '/roam' },
  ]);

  // The admin entry is only for admins (consistent with the server's admin authorization rule), so normal users do not walk into a 403.
  const footerItems = $derived<NavItem[]>([
    // /admin has no overview page, so point directly at the first item of the admin navigation.
    ...(isAdmin ? [{ href: '/admin/users', label: $t('nav.admin'), icon: Shield, active: path.startsWith('/admin') }] : []),
    { href: '/settings', label: $t('nav.settings'), icon: Settings, active: path.startsWith('/settings') },
  ]);

  const itemClass = (active: boolean) =>
    cn(
      'group flex h-8.5 items-center gap-2.5 rounded-md text-sm transition-colors',
      collapsed ? 'w-10 justify-center' : 'px-2.5',
      active ? 'bg-selected font-medium text-foreground' : 'text-foreground/75 hover:bg-muted hover:text-foreground'
    );
</script>

{#snippet navLink(item: NavItem)}
  <a
    href={item.href}
    class={itemClass(item.active)}
    aria-current={item.active ? 'page' : undefined}
    aria-label={item.accessibleLabel}
    title={collapsed ? (item.accessibleLabel ?? item.label) : undefined}
  >
    <item.icon class="size-4 shrink-0" aria-hidden="true" />
    <span class={collapsed ? 'sr-only' : 'truncate'}>{item.label}</span>
  </a>
{/snippet}

{#snippet groupLabel(text: string)}
  {#if collapsed}
    <div class="mx-auto my-2 h-px w-6 bg-sidebar-border" aria-hidden="true"></div>
  {:else}
    <div class="px-2.5 pb-1 pt-4 text-xs text-muted-foreground">{text}</div>
  {/if}
{/snippet}

<nav
  aria-label={$t('sidebar.label')}
  class={cn(
    'relative flex h-full flex-col gap-0.5 overflow-hidden px-2.5 py-3',
    collapsed && 'items-center px-3',
    overlayTitlebar && (collapsed ? (!inDrawer && 'pt-[3.25rem]') : 'pt-0')
  )}
  data-testid="app-sidebar"
>
  {#if overlayTitlebar && !collapsed}
    <div class="pointer-events-none absolute inset-x-0 top-[calc(3.25rem-1px)] border-b border-border" aria-hidden="true"></div>
  {/if}
  {#if overlayTitlebar && !inDrawer && collapsed}
    <!-- The collapsed title strip covers the rail border so it cannot cross the native window controls. -->
    <div class="fixed left-0 top-0 z-40 h-[3.25rem] w-16 border-b border-border bg-background" data-tauri-drag-region="deep" aria-hidden="true"></div>
  {/if}
  <div
    class={cn(
      'mb-2 flex h-9 items-center',
      collapsed ? 'justify-center' : 'justify-between pl-1.5',
      overlayTitlebar && !collapsed && 'h-[3.25rem]'
    )}
    style={overlayTitlebar && !collapsed ? 'padding-left: 5.875rem' : undefined}
    data-tauri-drag-region={overlayTitlebar && !collapsed ? 'deep' : undefined}
  >
    {#if !collapsed}
      <AppLogo />
    {/if}
    {#if !inDrawer && onToggleCollapse}
      <button
        type="button"
        onclick={onToggleCollapse}
        class="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground cursor-pointer"
        aria-label={collapsed ? $t('sidebar.expand') : $t('sidebar.collapse')}
        title={collapsed ? $t('sidebar.expand') : $t('sidebar.collapse')}
        data-testid="sidebar-collapse-toggle"
      >
        {#if collapsed}
          <PanelLeftOpen class="size-4" aria-hidden="true" />
        {:else}
          <PanelLeftClose class="size-4" aria-hidden="true" />
        {/if}
      </button>
    {/if}
  </div>

  <!-- Only the navigation body scrolls when the window is short: the brand stays at the top and the account menu stays at the bottom. -->
  <div
    class={cn('flex min-h-0 w-full flex-1 flex-col gap-0.5 overflow-y-auto overflow-x-hidden', collapsed && 'items-center')}
    data-testid="app-sidebar-scroll"
  >
    <section aria-label={$t('nav.roam')} class="flex w-full flex-col gap-0.5" data-testid="sidebar-roam">
      {@render groupLabel($t('nav.roam'))}
      {#each roamItems as item (item.href)}
        {@render navLink(item)}
      {/each}
    </section>

    <section aria-label={$t('sidebar.group.study')} class="flex w-full flex-col gap-0.5" data-testid="sidebar-study">
      {@render groupLabel($t('sidebar.group.study'))}
      {#each studyItems as item (item.href)}
        {@render navLink(item)}
      {/each}
    </section>

    {@render groupLabel($t('sidebar.group.library'))}
    {@render navLink(decksItem)}
    {#if !collapsed && decks.length > 0}
      <!-- Short windows drop the deck shortcuts so the primary navigation (including sync and settings) stays fully visible. -->
      <div
        class="ml-[1.0625rem] hidden [@media(min-height:800px)]:flex flex-col gap-0.5 border-l border-sidebar-border pl-2"
        data-testid="sidebar-decks"
      >
        {#each decks as deck (deck.id)}
          {@const active = currentDeckId === deck.id}
          <a
            href="/decks/{encodeURIComponent(deck.id)}"
            class={cn(
              'flex h-8 items-center gap-2 rounded-md px-2.5 text-[13px] transition-colors',
              active ? 'bg-selected font-medium text-foreground' : 'text-foreground/70 hover:bg-muted hover:text-foreground'
            )}
            aria-current={active ? 'page' : undefined}
          >
            <span class="truncate">{deck.name}</span>
            {#if deck.due}
              <span class="ml-auto text-xs tabular-nums text-muted-foreground" aria-hidden="true">{deck.due}</span>
              <span class="sr-only">{$t('sidebar.due_count', { count: deck.due })}</span>
            {/if}
          </a>
        {/each}
        <a
          href="/decks"
          class="flex h-8 items-center rounded-md px-2.5 text-xs text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
        >
          {$t('sidebar.all_decks')}
        </a>
      </div>
    {/if}
    {#each libraryItems as item (item.href)}
      {@render navLink(item)}
    {/each}

    <div class="min-h-6 flex-1"></div>

    {#if typeof window !== 'undefined' && '__ENGRAM_DESKTOP__' in window}
      {@render navLink({href: '/decks?sync=1', label: $t('client.sync'), icon: RefreshCw, active: false})}
    {/if}
    {#each footerItems as item (item.href)}
      {@render navLink(item)}
    {/each}
  </div>

  <div class={cn('mt-2 border-t border-sidebar-border pt-2', collapsed ? 'w-10' : 'w-full')}>
    <UserMenu {collapsed} {version} />
  </div>

  {#if typeof window !== 'undefined' && '__ENGRAM_DESKTOP__' in window && version}
  <div
    class="w-full shrink-0 pt-1 text-center text-[11px] text-muted-foreground"
    title={$t('client.version', { version })}
    >
    {collapsed ? version : $t('client.version', { version })}
  </div>
  {/if}
</nav>
