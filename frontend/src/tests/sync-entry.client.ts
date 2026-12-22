import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import AppSidebar from '../lib/components/shell/AppSidebar.svelte';
import DecksView from '../lib/views/DecksView.svelte';
import { apiClient } from '../lib/api';
import { autoState, deckReports } from '../lib/client-sync';
import { setLocale } from '../lib/i18n';
import { matchRoute, navigate, routeStore } from '../lib/router';

/**
 * Desktop sync entry layout: the sidebar keeps its sync entry on every deck page, while the deck list
 * header only shows the compact auto-sync status (no separate "Sync" button next to it).
 */
describe('desktop sync entry', () => {
  let instance: ReturnType<typeof mount> | null = null;
  let stored: Map<string, string>;

  beforeEach(() => {
    setLocale('zh-CN');
    // happy-dom leaves window.localStorage undefined under this configuration, so each test gets an in-memory one.
    stored = new Map();
    Object.defineProperty(window, 'localStorage', {
      configurable: true,
      value: {
        getItem: (key: string) => stored.get(key) ?? null,
        setItem: (key: string, value: string) => void stored.set(key, String(value)),
        removeItem: (key: string) => void stored.delete(key),
        clear: () => stored.clear(),
      },
    });
    (window as Window & { __ENGRAM_DESKTOP__?: boolean }).__ENGRAM_DESKTOP__ = true;
    autoState.set({ selected: ['d1'], address: 'https://engram.example.com', status: 'complete', last: '', conflicts: 0 });
  });

  afterEach(() => {
    if (instance) unmount(instance);
    instance = null;
    document.body.innerHTML = '';
    delete (window as Window & { __ENGRAM_DESKTOP__?: boolean }).__ENGRAM_DESKTOP__;
    autoState.set({ selected: [], address: '', status: 'disabled', last: '', conflicts: 0 });
    deckReports.set([]);
    vi.restoreAllMocks();
    window.history.replaceState({}, '', '/');
    routeStore.set(matchRoute('/'));
  });

  async function flush(): Promise<void> {
    for (let i = 0; i < 20; i++) await Promise.resolve();
    flushSync();
    await new Promise((resolve) => setTimeout(resolve, 0));
    flushSync();
  }

  async function mountDecks(address: string): Promise<HTMLElement> {
    window.history.replaceState({}, '', address);
    routeStore.set(matchRoute(address));
    vi.spyOn(apiClient, 'getDecks').mockResolvedValue({ decks: [] });
    vi.spyOn(apiClient, 'getDeckQueueCounts').mockResolvedValue({ decks: [] });
    vi.spyOn(apiClient, 'getShareInvites').mockResolvedValue({ invites: [] } as never);
    const target = document.createElement('div');
    document.body.appendChild(target);
    instance = mount(DecksView, { target });
    await flush();
    return target;
  }

  it('keeps the sidebar sync entry on the deck list', async () => {
    routeStore.set(matchRoute('/decks'));
    const target = document.createElement('div');
    document.body.appendChild(target);
    instance = mount(AppSidebar, { target });
    await flush();
    const link = target.querySelector('a[href="/decks?sync=1"]');
    expect(link).not.toBeNull();
    expect(link?.textContent).toContain('同步');
  });

  it('shows only the status in the deck list header', async () => {
    const target = await mountDecks('/decks');
    const header = target.querySelector('header');
    expect(header).not.toBeNull();
    expect(header!.textContent).toContain('已同步');
    const labels = Array.from(header!.querySelectorAll('button')).map((button) => button.textContent?.trim());
    expect(labels).toContain('已同步');
    expect(labels).not.toContain('同步');
  });

  it('opens the sync dialog from the sidebar link while already on the deck list', async () => {
    await mountDecks('/decks');
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();

    navigate('/decks?sync=1');
    await flush();
    const dialog = document.body.querySelector('[role="dialog"]');
    expect(dialog).not.toBeNull();
    expect(dialog!.textContent).toContain('卡组同步');

    (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await flush();
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();
    expect(window.location.pathname + window.location.search).toBe('/decks');

    // Following the same sidebar entry again reopens it without rebuilding the deck list.
    navigate('/decks?sync=1');
    await flush();
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull();
  });
  it('selects all downloaded replicas and reserves download actions for missing decks', async () => {
    await mountDecks('/decks?sync=1');
    const result = {
      status: 'ready', Legacy: false, ContentOnly: false, Pulled: 0, Pushed: 0, Conflicts: 0,
      decks: [
        { id: 'd1', name: '新版', downloaded: true, native: true },
        { id: 'legacy', name: '旧版', downloaded: true, native: false },
        { id: 'missing', name: '未下载', downloaded: false, native: false },
      ],
    };
    const request = vi.spyOn(apiClient, 'request').mockResolvedValue(result);
    const dialog = document.body.querySelector('[role="dialog"]')!;
    const manage = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.trim() === '管理卡组');
    manage?.click();
    await flush();
    const labels = Array.from(dialog.querySelectorAll('input[type="checkbox"]')).map(input => input.getAttribute('aria-label'));
    expect(labels).toContain('自动同步 新版');
    expect(labels).toContain('自动同步 旧版');
    expect(labels).not.toContain('自动同步 未下载');
    expect(Array.from(dialog.querySelectorAll('button')).filter(button => button.textContent?.trim() === '下载')).toHaveLength(1);
    expect(Array.from(dialog.querySelectorAll('button')).some(button => button.textContent?.trim() === '同步')).toBe(false);
    expect(request).toHaveBeenCalled();
    deckReports.set([{id:'d1',status:'conflicts',reason:'media_conflict',pulled:0,pushed:0,conflicts:1,pending:0,skipped:0}]);
    await flush();
    expect(dialog.textContent).toContain('两端同名媒体的内容不同');
  });

});
