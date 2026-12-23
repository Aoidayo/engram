import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import AppSidebar from '../lib/components/shell/AppSidebar.svelte';
import DecksView from '../lib/views/DecksView.svelte';
import { apiClient } from '../lib/api';
import { authStore } from '../lib/auth';
import { get } from 'svelte/store';
import { autoState, deckReports, isDesktopClient, localSyncChanges, replicaDecks } from '../lib/client-sync';
import { setLocale } from '../lib/i18n';
import { matchRoute, navigate, routeStore } from '../lib/router';

/**
 * The sidebar and the deck-list header open sync settings. Individual deck
 * rows own their one-time sync actions.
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
    delete (window as Window & { wails?: object }).wails;
    autoState.set({ selected: [], address: '', status: 'disabled', last: '', conflicts: 0 });
    deckReports.set([]);
    localSyncChanges.set({});
    replicaDecks.set([]);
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

  async function mountDecks(address: string, decks: Awaited<ReturnType<typeof apiClient.getDecks>>['decks'] = []): Promise<HTMLElement> {
    window.history.replaceState({}, '', address);
    routeStore.set(matchRoute(address));
    vi.spyOn(apiClient, 'getDecks').mockResolvedValue({ decks });
    vi.spyOn(apiClient, 'getDeckQueueCounts').mockResolvedValue({ decks: [] });
    vi.spyOn(apiClient, 'getDeckDownloadSize').mockResolvedValue({ gzip_bytes: 0, media_bytes: 0 });
    vi.spyOn(apiClient, 'getShareInvites').mockResolvedValue({ invites: [] } as never);
    const target = document.createElement('div');
    document.body.appendChild(target);
    instance = mount(DecksView, { target });
    await flush();
    return target;
  }

  it('shows download sizes together and keeps them visible during a revisit', async () => {
    const auth = get(authStore);
    authStore.set({ ...auth, authenticated: true, user: { id: 'size-owner' } as NonNullable<typeof auth.user> });
    try {
      const decks = ['size-first', 'size-second'].map(id => ({
        id, name: id, description: '', new_per_day: 20, reviews_per_day: 200,
        preset_id: 'preset', created_at: '', role: 'owner' as const,
      }));
      const target = await mountDecks('/decks', decks);
      const size = (root: HTMLElement, id: string) => root.querySelector('[data-testid="deck-download-size-' + id + '"]')?.textContent?.trim();
      expect(size(target, 'size-first')).toContain('MB');
      await unmount(instance!);
      instance = null;

      vi.spyOn(apiClient, 'getDecks').mockResolvedValue({ decks });
      const pending = Promise.withResolvers<{ gzip_bytes: number; media_bytes: number }>();
      vi.spyOn(apiClient, 'getDeckDownloadSize').mockResolvedValueOnce({ gzip_bytes: 1000000, media_bytes: 0 }).mockReturnValueOnce(pending.promise);
      const revisit = document.createElement('div');
      document.body.appendChild(revisit);
      instance = mount(DecksView, { target: revisit });
      await flush();
      expect(size(revisit, 'size-first')).toBe('0.00 MB');
      expect(size(revisit, 'size-second')).toBe('0.00 MB');
      pending.resolve({ gzip_bytes: 1000000, media_bytes: 0 });
      await flush();
      expect(size(revisit, 'size-first')).toBe('1.00 MB');
      expect(size(revisit, 'size-second')).toBe('1.00 MB');
    } finally {
      authStore.set(auth);
    }
  });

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

  it('shows the sync entry in the Wails desktop shell', async () => {
    delete (window as Window & { __ENGRAM_DESKTOP__?: boolean }).__ENGRAM_DESKTOP__;
    (window as Window & { wails?: object }).wails = {};

    routeStore.set(matchRoute('/decks'));
    const target = document.createElement('div');
    document.body.appendChild(target);
    instance = mount(AppSidebar, { target });
    await flush();

    expect(isDesktopClient()).toBe(true);
    expect(target.querySelector('a[href="/decks?sync=1"]')?.textContent).toContain('同步');
  });

  it('opens settings from the Sync button next to the overall status', async () => {
    const target = await mountDecks('/decks');
    const header = target.querySelector('header')!;
    expect(header.textContent).toContain('已同步');
    const button = header.querySelector<HTMLButtonElement>('[data-testid="deck-list-sync"]')!;
    expect(button.textContent).toContain('同步');
    button.click();
    await flush();
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('卡组同步');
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
    expect(labels).toContain('选择 新版');
    expect(labels).toContain('选择 旧版');
    expect(labels).not.toContain('选择 未下载');
    expect(Array.from(dialog.querySelectorAll('button')).filter(button => button.textContent?.trim() === '下载')).toHaveLength(1);
    expect(Array.from(dialog.querySelectorAll('button')).some(button => button.textContent?.trim() === '同步')).toBe(false);
    expect(request).toHaveBeenCalled();
    deckReports.set([{id:'d1',status:'conflicts',reason:'media_conflict',pulled:0,pushed:0,conflicts:1,pending:0,skipped:0}]);
    await flush();
    expect(dialog.textContent).toContain('两端同名媒体的内容不同');
  });

  it('shows download immediately when a cached replica is deleted locally', async () => {
    await mountDecks('/decks?sync=1', [{
      id: 'local-board', name: '板子', description: '', new_per_day: 20, reviews_per_day: 200,
      preset_id: 'preset', created_at: '', role: 'owner',
    }]);
    const request = vi.spyOn(apiClient, 'request').mockResolvedValue({
      status: 'ready', Legacy: false, ContentOnly: false, Pulled: 0, Pushed: 0, Conflicts: 0,
      decks: [{ id: 'd1', name: '板子', local_id: 'local-board', downloaded: true, native: true }],
    });
    vi.spyOn(apiClient, 'deleteDeck').mockResolvedValue({ deleted: true });
    deckReports.set([{ id: 'd1', status: 'complete', pulled: 0, pushed: 0, conflicts: 0, pending: 0, skipped: 0 }]);
    const button = (label: string) => Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'))
      .find(element => element.textContent?.trim() === label);
    button('管理卡组')!.click();
    await flush();
    expect(document.querySelector('[aria-label="选择 板子"]')).not.toBeNull();

    (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await flush();
    document.querySelector<HTMLButtonElement>('[data-testid="deck-delete-btn-local-board"]')!.click();
    await flush();
    document.querySelector<HTMLButtonElement>('[data-testid="deck-delete-confirm"]')!.click();
    await flush();
    navigate('/decks?sync=1');
    await flush();
    expect(button('下载')).toBeDefined();
    expect(document.querySelector('[aria-label="选择 板子"]')).toBeNull();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('offers a one-time sync for checked downloads when auto sync is off', async () => {
    autoState.update(state => ({ ...state, selected: [], status: 'connected' }));
    const requests = vi.spyOn(apiClient, 'request')
      .mockResolvedValueOnce({ status: 'ready', Pulled: 0, Pushed: 0, Conflicts: 0,
        decks: [{ id: 'd1', name: '英语', downloaded: true, native: true }] })
      .mockResolvedValueOnce({ status: 'synced', Pulled: 0, Pushed: 1, Conflicts: 0 });
    await mountDecks('/decks?sync=1');
    const dialog = document.querySelector('[role="dialog"]')!;
    const button = (label: string) => Array.from(dialog.querySelectorAll('button'))
      .find(element => element.textContent?.trim() === label)!;
    button('查看服务器卡组').click();
    await flush();
    expect(button('立即同步').disabled).toBe(true);
    dialog.querySelector<HTMLInputElement>('[aria-label="选择 英语"]')!.click();
    await flush();
    expect(button('立即同步').disabled).toBe(false);
    button('立即同步').click();
    await flush();
    expect(requests).toHaveBeenLastCalledWith('/api/v1/client/sync', expect.objectContaining({
      body: JSON.stringify({ action: 'manual', selected: ['d1'] }),
    }));
    expect(dialog.textContent).toContain('上传 1 条');
    expect(dialog.textContent).toContain('自动同步尚未启用');
  });

  it('shows replica status on its deck row and only syncs the row that is clicked', async () => {
    autoState.update(state => ({ ...state, selected: [], status: 'connected' }));
    const row = (id: string, name: string) => ({
      id, name, description: '', new_per_day: 20, reviews_per_day: 200,
      preset_id: 'preset', created_at: '', role: 'owner' as const,
    });
    replicaDecks.set([
      { id: 'remote-english', local_id: 'local-english', name: '英语', downloaded: true, native: true },
      { id: 'remote-board', local_id: 'local-board', name: '板子', downloaded: true, native: true },
    ]);
    const automatic = { id: 'remote-english', mode: 'auto' as const, status: 'failed', reason: 'reauthorize',
      last_success: '2026-12-22T09:00:00Z', finished_at: '2026-12-22T09:30:00Z', pulled: 0, pushed: 0, conflicts: 0, pending: 0, skipped: 0 };
    deckReports.set([automatic]);
    localSyncChanges.set({ 'remote-english': true });
    const requests = vi.spyOn(apiClient, 'request').mockResolvedValueOnce({
      status: 'synced', Pulled: 0, Pushed: 1, Conflicts: 0, local_changes: { 'remote-english': false },
      reports: [{ ...automatic, mode: 'manual', status: 'complete', reason: undefined, last_success: '2026-12-22T10:00:00Z', finished_at: '2026-12-22T10:00:00Z', pushed: 1 }],
    });
    const target = await mountDecks('/decks', [row('local-english', '英语'), row('local-board', '板子'), row('local-only', '本地')]);
    const english = target.querySelector<HTMLButtonElement>('[data-testid="deck-manual-sync-local-english"]')!;
    const status = target.querySelector<HTMLButtonElement>('[data-testid="deck-sync-status-local-english"]')!;
    const details = () => document.querySelector('[data-testid="deck-sync-details-local-english"]');
    const deckLink = (id: string) => target.querySelector(`[data-testid="deck-card-${id}"] a[href="/decks/${id}"]`)!;
    expect(deckLink('local-english').classList.contains('after:inset-0')).toBe(false);
    expect(deckLink('local-board').classList.contains('after:inset-0')).toBe(false);
    expect(deckLink('local-only').classList.contains('after:inset-0')).toBe(false);
    expect(status.textContent).toContain('同步失败');
    expect(status.textContent).not.toContain('授权失效或权限不足');
    expect(status.querySelector('time')?.dateTime).toBe('2026-12-22T09:30:00Z');
    expect(details()).toBeNull();
    expect(target.querySelector('[data-testid="deck-manual-sync-local-only"]')).toBeNull();

    status.click();
    await flush();
    expect(details()?.textContent).toContain('自动同步');
    expect(details()?.textContent).toContain('手动同步');
    expect(details()?.textContent).toContain('授权失效或权限不足');
    expect(details()?.textContent).toContain('本地有待同步改动');
    expect(requests).not.toHaveBeenCalled();
    (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await flush();

    english.click();
    await flush();
    expect(requests).toHaveBeenCalledTimes(1);
    expect(requests).toHaveBeenLastCalledWith('/api/v1/client/sync', expect.objectContaining({
      body: JSON.stringify({ action: 'manual', selected: ['remote-english'] }),
    }));
    expect(status.textContent).toContain('已同步');
    status.click();
    await flush();
    expect(Array.from(details()!.querySelectorAll('time'), time => time.dateTime)).toEqual(['2026-12-22T09:30:00Z', '2026-12-22T09:00:00Z', '2026-12-22T10:00:00Z']);
    expect(details()?.textContent).toContain('上次同步时一致');
    expect(details()?.textContent).toContain('授权失效或权限不足');
    expect(target.querySelector('[data-testid="deck-sync-status-local-board"]')?.textContent).toContain('暂无记录');
    expect(target.querySelector('header')?.textContent).toContain('已同步 1/2');
  });

});
