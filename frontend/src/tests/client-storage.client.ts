import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import ClientStorageSection from '../lib/components/settings/ClientStorageSection.svelte';
import { apiClient } from '../lib/api';
import { setLocale } from '../lib/i18n';

describe('Wails client storage settings', () => {
  let instance: ReturnType<typeof mount> | null = null;
  let quit: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    setLocale('zh-CN');
    quit = vi.fn();
    Object.defineProperty(window, 'wails', { configurable: true, value: {} });
    Object.defineProperty(window, 'runtime', { configurable: true, value: { Quit: quit } });
    vi.useFakeTimers();
  });

  afterEach(() => {
    if (instance) unmount(instance);
    instance = null;
    document.body.innerHTML = '';
    delete (window as Window & { wails?: object }).wails;
    delete (window as Window & { runtime?: object }).runtime;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  async function flush(): Promise<void> {
    for (let index = 0; index < 20; index++) await Promise.resolve();
    flushSync();
    await Promise.resolve();
    flushSync();
  }

  it('queues a new directory and restarts the Wails client', async () => {
    const request = vi.spyOn(apiClient, 'request')
      .mockResolvedValueOnce({
        data_dir: 'C:\\Users\\example\\AppData\\Roaming\\Engram\\local',
        webview_dir: 'C:\\Users\\example\\AppData\\Local\\Engram\\WebView2',
        source: 'default',
        configurable: true,
      })
      .mockResolvedValueOnce({
        data_dir: 'C:\\Users\\example\\AppData\\Roaming\\Engram\\local',
        webview_dir: 'C:\\Users\\example\\AppData\\Local\\Engram\\WebView2',
        source: 'settings',
        configurable: true,
        restart_needed: true,
      });

    const target = document.createElement('div');
    document.body.appendChild(target);
    instance = mount(ClientStorageSection, { target });
    await flush();

    expect(target.textContent).toContain('Engram\\local');
    const input = target.querySelector<HTMLInputElement>('[data-testid="client-storage-directory"]')!;
    input.value = 'D:\\EngramData';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    target.querySelector<HTMLButtonElement>('[data-testid="client-storage-save"]')!.click();
    await flush();

    expect(request).toHaveBeenCalledWith('/api/v1/client/storage');
    expect(request).toHaveBeenLastCalledWith('/api/v1/client/storage', {
      method: 'POST',
      body: JSON.stringify({ data_dir: 'D:\\EngramData' }),
    });
    await vi.advanceTimersByTimeAsync(250);
    expect(quit).toHaveBeenCalledOnce();
  });
});
