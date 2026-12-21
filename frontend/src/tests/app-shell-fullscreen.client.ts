import { describe, it, expect, afterEach } from 'vitest';
import { mount, unmount, flushSync, createRawSnippet } from 'svelte';
import AppShell from '../lib/components/shell/AppShell.svelte';

const desktopWindow = window as Window & {
  __ENGRAM_MACOS_TITLEBAR__?: boolean;
  __ENGRAM_MACOS_FULLSCREEN__?: boolean;
};

describe('macOS fullscreen layout', () => {
  let instance: ReturnType<typeof mount> | undefined;

  afterEach(async () => {
    if (instance) await unmount(instance);
    instance = undefined;
    document.body.innerHTML = '';
    delete desktopWindow.__ENGRAM_MACOS_TITLEBAR__;
    delete desktopWindow.__ENGRAM_MACOS_FULLSCREEN__;
  });

  it.each([false, true])('removes native titlebar spacing in fullscreen and restores it on exit (initial fullscreen: %s)', (initialFullscreen) => {
    desktopWindow.__ENGRAM_MACOS_TITLEBAR__ = true;
    desktopWindow.__ENGRAM_MACOS_FULLSCREEN__ = initialFullscreen;
    const target = document.createElement('div');
    document.body.appendChild(target);
    const children = createRawSnippet(() => ({ render: () => '<div>Content</div>' }));
    instance = mount(AppShell, { target, props: { children } });
    flushSync();
    const hasNativeSpacing = () => target.querySelector('[data-tauri-drag-region]') !== null;
    expect(hasNativeSpacing()).toBe(!initialFullscreen);

    for (const fullscreen of [true, false]) {
      desktopWindow.__ENGRAM_MACOS_FULLSCREEN__ = fullscreen;
      window.dispatchEvent(new Event('engram:macos-fullscreen'));
      flushSync();
      expect(hasNativeSpacing()).toBe(!fullscreen);
    }
  });
});
