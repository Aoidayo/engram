<script lang="ts">
  import { setContext, untrack, type Snippet } from 'svelte';
  import { READING_FOCUS, type ReadingFocusRoute, type SetReadingFocus } from './reading-focus';
  import { Dialog as BitsDialog } from 'bits-ui';
  import { Menu } from '@lucide/svelte';
  import { t } from '../../i18n';
  import { routeStore } from '../../router';
  import { authStore } from '../../auth';
  import { desktop, startSync, requestSync, deferSync } from '../../client-sync';
  import { apiClient } from '../../api';
  import { cn } from '../ui/utils';
  import Button from '../ui/Button.svelte';
  import LanguageSwitcher from '../LanguageSwitcher.svelte';
  import ThemeToggle from './ThemeToggle.svelte';
  import AppLogo from './AppLogo.svelte';
  import AppSidebar from './AppSidebar.svelte';
  import { sidebarCollapsed, setSidebarCollapsed, refreshSidebarDecks, handleDataChanged } from './sidebar';

  /**
   * App shell: picks one of three layouts by route and login state.
   *
   * - sidebar: regular pages when logged in. On desktop the sidebar is persistent (collapsible into an icon rail); on narrow screens it becomes a top bar + drawer.
   * - focus: the review page. No app bar and no navigation: a long card needs the height, and the page carries its own exit link.
   * - bare: logged-out pages such as login, registration and password recovery, plus public pages accessed while logged out (share browsing, unsubscribe).
   *
   * While the session is still loading it lays out as "logged in": the vast majority of visits come from logged-in users, and drawing the sidebar first and then switching away
   * in the rare cases causes far less jank than jumping from no sidebar to a sidebar on every load.
   */
  interface Props {
    version?: string;
    children: Snippet;
  }

  let { version = '', children }: Props = $props();

  // These pages hide app navigation whether or not you are logged in: they are steps before entering the app.
  const BARE_ROUTES = new Set([
    'login',
    'totp-login',
    'register',
    'setup',
    'forgot-password',
    'reset-password',
    'verify-email',
    'confirm-email-change',
    'unsubscribe',
  ]);
  const FOCUS_ROUTES = new Set(['review']);

  const routeName = $derived($routeStore.route?.name ?? '');
  // Roam writes its selected deck with replaceAddress, which deliberately leaves the route store
  // untouched so the view is not remounted. Key the backdrop off the route itself; otherwise the
  // page canvas stays white while the roam header and controls use the reading-stage colour.
  const readingStage = $derived(routeName === 'review' || routeName === 'roam');
  const signedOut = $derived($authStore.initialized && !$authStore.authenticated);
  const layout = $derived<'sidebar' | 'focus' | 'bare'>(
    BARE_ROUTES.has(routeName) || signedOut ? 'bare' : FOCUS_ROUTES.has(routeName) ? 'focus' : 'sidebar'
  );
  // macOS desktop shell: the native title bar is transparent and the traffic lights sit inside our top bar.
  const macOSWindow = typeof window === 'undefined' ? undefined : window as Window & {
    __ENGRAM_MACOS_TITLEBAR__?: boolean;
    __ENGRAM_MACOS_FULLSCREEN__?: boolean;
  };
  let fullscreen = $state(macOSWindow?.__ENGRAM_MACOS_FULLSCREEN__ === true);
  const overlayTitlebar = $derived(macOSWindow?.__ENGRAM_MACOS_TITLEBAR__ === true && !fullscreen);
  // In native fullscreen the traffic lights are hidden, so the normal layout can use that space.
  $effect(() => {
    if (!macOSWindow?.__ENGRAM_MACOS_TITLEBAR__) return;
    const updateFullscreen = () => { fullscreen = macOSWindow.__ENGRAM_MACOS_FULLSCREEN__ === true; };
    macOSWindow.addEventListener('engram:macos-fullscreen', updateFullscreen);
    updateFullscreen();
    return () => macOSWindow.removeEventListener('engram:macos-fullscreen', updateFullscreen);
  });

  let drawerOpen = $state(false);
  let focusRoute = $state<ReadingFocusRoute | null>(null);
  $effect(() => {
    if (typeof window === 'undefined') return;
    const ios = window as Window & { __ENGRAM_IOS__?: boolean };
    if (!ios.__ENGRAM_IOS__ || layout !== 'sidebar' || hideChrome || drawerOpen) return;
    let origin: { x: number; y: number } | undefined;
    const start = (event: TouchEvent) => {
      const touch = event.touches[0];
      const target = event.target;
      origin = event.touches.length === 1 && touch && touch.clientX <= 32 &&
        target instanceof Element && !target.closest('input,textarea,select,button,a,[contenteditable],iframe,[role="dialog"]')
        ? { x: touch.clientX, y: touch.clientY } : undefined;
    };
    const finish = (event: TouchEvent) => {
      if (!origin) return;
      const touch = event.changedTouches[0];
      if (!touch) { origin = undefined; return; }
      const dx = touch.clientX - origin.x;
      const dy = touch.clientY - origin.y;
      origin = undefined;
      if (dx >= 64 && dx >= 2 * Math.abs(dy) && window.innerWidth < 1024) drawerOpen = true;
    };
    const cancel = () => { origin = undefined; };
    window.addEventListener('touchstart', start, { passive: true });
    window.addEventListener('touchend', finish, { passive: true });
    window.addEventListener('touchcancel', cancel);
    return () => {
      window.removeEventListener('touchstart', start);
      window.removeEventListener('touchend', finish);
      window.removeEventListener('touchcancel', cancel);
    };
  });

  const hideChrome = $derived(routeName === focusRoute);
  // A drawer opened in a narrow window must not stay overlaid on top of the desktop sidebar after widening the window.
  $effect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return undefined;
    const desktop = window.matchMedia('(min-width: 1024px)');
    const closeOnDesktop = () => {
      if (desktop.matches) drawerOpen = false;
    };
    closeOnDesktop();
    desktop.addEventListener('change', closeOnDesktop);
    return () => desktop.removeEventListener('change', closeOnDesktop);
  });
  setContext<SetReadingFocus>(READING_FOCUS, (route, enabled) => {
    if (enabled) focusRoute = route;
    else if (untrack(() => focusRoute) === route) focusRoute = null;
  });

  // Roaming keeps any cached badges without asking the scheduler for a new queue count.
  const mayRefreshSidebar = () => $authStore.authenticated && routeName !== 'roam' && routeName !== 'roam-today';

  // The sidebar's deck list and due counts stay in sync with writes: creating, deleting or renaming decks in a page, or adding/removing cards,
  // never changes the route, and refreshing only "when the page changes" would keep showing a stale list until the whole page is reloaded.
  $effect(() => {
    const user = $authStore.user?.id;
    if (desktop && user && $authStore.authenticated) return untrack(startSync);
    return undefined;
  });
  $effect(() => {
    if (desktop) deferSync(/^\/review(?:\/|$)|\/notes\/|\/note-types/.test($routeStore.path));
  });
  apiClient.onDataChanged = (kind) => {
    if (desktop && $authStore.authenticated) requestSync();
    if ($authStore.authenticated) handleDataChanged(apiClient, kind, mayRefreshSidebar);
  };

  // Changing page closes the drawer: links inside the drawer are handled by the global route proxy and do not trigger closing themselves.
  // At the same time it refreshes the sidebar's per-deck due counts (throttled), so after reviewing or adding/removing decks the new numbers are there when you reach another page.
  $effect(() => {
    void $routeStore.path;
    drawerOpen = false;
    void refreshSidebarDecks(apiClient, false, mayRefreshSidebar);
  });
</script>

{#if layout === 'sidebar'}
  <!-- --app-header-h is the height of the narrow-screen top bar, zero once the bar is hidden; a page that fills the viewport
       below the bar subtracts it, the way the selection bar reads --app-sidebar-w. -->
  <div
    class={cn('flex min-h-screen bg-background text-foreground',
      overlayTitlebar
        ? '[--app-header-h:3.25rem]'
        : hideChrome ? '[--app-header-h:0px]' : '[--app-header-h:3.5rem] lg:[--app-header-h:0px]',
      overlayTitlebar && (hideChrome ? '[--app-titlebar-h:3.25rem]' : '[--app-titlebar-h:0px] lg:[--app-titlebar-h:3.25rem]'))}
    style="--app-sidebar-normal-w: {$sidebarCollapsed ? '4rem' : '15rem'}; --app-sidebar-w: {hideChrome ? '0px' : 'var(--app-sidebar-normal-w)'}"
  >
    {#if !hideChrome}
      <aside
        class={cn(
          'app-sidebar sticky top-0 hidden h-screen shrink-0 border-r border-sidebar-border bg-sidebar transition-[width] duration-200 ease-out lg:block',
          $sidebarCollapsed ? 'w-16' : 'w-60'
        )}
      >
        <AppSidebar collapsed={$sidebarCollapsed} onToggleCollapse={() => setSidebarCollapsed(!$sidebarCollapsed)} {overlayTitlebar} {version} />
      </aside>
    {/if}

    <div class="flex min-w-0 flex-1 flex-col">
      {#if overlayTitlebar}
        <!-- macOS desktop: a transparent title strip that lines up with the sidebar brand row.
             In wide layouts it spans the main column; while reading focus hides the chrome it spans every width. -->
        <div
          class={cn('sticky top-0 z-30 h-(--app-header-h) shrink-0 border-b border-border', readingStage && hideChrome ? 'bg-reading-stage' : 'bg-background', hideChrome ? 'block' : 'hidden lg:block')}
          data-tauri-drag-region="deep"
          aria-hidden="true"
        ></div>
      {/if}
      <!-- Narrow-screen top bar: the sidebar folds into a drawer, so only the button that opens it and the brand stay here. -->
      {#if !hideChrome}
        <header
          class={cn(
            'sticky top-0 z-30 flex h-(--app-header-h) items-center gap-2 border-b border-border px-3 lg:hidden',
            overlayTitlebar ? 'bg-background' : 'bg-background/85 backdrop-blur-md'
          )}
          style={overlayTitlebar ? 'padding-left: 6.5rem' : undefined}
          data-tauri-drag-region={overlayTitlebar ? 'deep' : undefined}
        >
          <BitsDialog.Root bind:open={drawerOpen}>
            <BitsDialog.Trigger
              class="inline-flex size-9 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground cursor-pointer"
              aria-label={$t('sidebar.open')}
              data-testid="sidebar-drawer-trigger"
            >
              <Menu class="size-5" aria-hidden="true" />
            </BitsDialog.Trigger>
            <BitsDialog.Portal>
              <BitsDialog.Overlay
                class={cn('fixed inset-0 z-50 bg-overlay', 'data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=closed]:animate-out data-[state=closed]:fade-out-0')}
              />
              <BitsDialog.Content
                onOpenAutoFocus={(event) => {
                  event.preventDefault();
                  requestAnimationFrame(() => document.querySelector<HTMLElement>('[data-testid="sidebar-drawer-title"]')?.focus());
                }}
                class={cn('fixed inset-y-0 left-0 z-50 w-60 max-w-[85vw] border-r border-sidebar-border bg-sidebar shadow-xl', 'duration-200 data-[state=open]:animate-in data-[state=open]:slide-in-from-left data-[state=closed]:animate-out data-[state=closed]:slide-out-to-left')}
              >
                <BitsDialog.Title class="sr-only" tabindex={-1} data-testid="sidebar-drawer-title">{$t('sidebar.label')}</BitsDialog.Title>
                <AppSidebar inDrawer {overlayTitlebar} {version} />
              </BitsDialog.Content>
            </BitsDialog.Portal>
          </BitsDialog.Root>
          <AppLogo />
        </header>
      {/if}

      <main class={cn('min-w-0 flex-1', readingStage && 'bg-reading-stage')}>
        {@render children()}
      </main>
    </div>
  </div>
{:else if layout === 'focus'}
  <div class={cn('flex min-h-screen flex-col text-foreground', readingStage ? 'bg-reading-stage' : 'bg-background', overlayTitlebar && 'pt-[3.25rem]')}>
    {#if overlayTitlebar}
      <div class="fixed inset-x-0 top-0 z-40 h-[3.25rem] border-b border-border bg-reading-stage" data-tauri-drag-region="deep" aria-hidden="true"></div>
    {/if}
    <main class="min-w-0 flex-1">
      {@render children()}
    </main>
  </div>
{:else}
  <div class="flex min-h-screen flex-col bg-background text-foreground">
    <header
      class={cn(
        'flex items-center justify-between gap-3',
        overlayTitlebar ? 'h-[3.25rem] border-b border-border pr-4' : 'h-14 px-4 sm:px-6'
      )}
      style={overlayTitlebar ? 'padding-left: 6.5rem' : undefined}
      data-tauri-drag-region={overlayTitlebar ? 'deep' : undefined}
    >
      <AppLogo />
      <div class="flex items-center gap-2">
        <ThemeToggle />
        <LanguageSwitcher />
        {#if !$authStore.authenticated}
          <Button variant="primary" size="sm" href="/login" testId="nav-login-link">
            {$t('nav.login')}
          </Button>
        {/if}
      </div>
    </header>
    <main class="min-w-0 flex-1">
      {@render children()}
    </main>
    <footer class="py-6 text-center text-xs text-muted-foreground">
      <a
        href="https://github.com/bestnite/engram"
        target="_blank"
        rel="noreferrer noopener"
        class="font-medium transition-colors hover:text-foreground"
      >
        {$t('app.name')}
      </a>
      {#if version}
        <span aria-hidden="true"> · </span>
        <span>{version}</span>
      {/if}
    </footer>
  </div>
{/if}
