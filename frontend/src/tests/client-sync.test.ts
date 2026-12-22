import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient } from '../lib/api';
import { createQueue, deferSync, requestSync, startSync } from '../lib/client-sync';

const result = { decks: [], status: 'synced', Legacy: false, ContentOnly: false, Pulled: 0, Pushed: 0, Conflicts: 0 };

describe('desktop sync scheduling', () => {
  let stop: (() => void) | undefined;
  const events = new EventTarget();
  const network = { onLine: true };

  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal('window', events);
    vi.stubGlobal('navigator', network);
    network.onLine = true;
    deferSync(false);
  });
  afterEach(() => {
    stop?.();
    stop = undefined;
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  function start(next = vi.fn(async () => result)) {
    vi.spyOn(apiClient, 'request').mockImplementation(async (_path, options) => {
      switch (JSON.parse(String(options?.body)).action) {
        case 'status': return { ...result, status: 'enabled', address: 'https://example.com', selected: ['deck'] };
        case 'saved': return { ...result, status: 'ready' };
        case 'auto': return next();
        default: throw new Error('unexpected sync action');
      }
    });
    stop = startSync();
    return next;
  }

  it('increases the delay after idle checks and caps it at five minutes', async () => {
    const run = start();
    for (const [index, delay] of [30, 60, 120, 240, 300, 300].entries()) {
      await vi.advanceTimersByTimeAsync(delay * 1000 - 1);
      expect(run).toHaveBeenCalledTimes(index);
      await vi.advanceTimersByTimeAsync(1);
      expect(run).toHaveBeenCalledTimes(index + 1);
    }
  });

  it('does not sync on focus, network recovery or leaving an editor', async () => {
    const run = start();
    deferSync(true);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(run).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(10_000);
    deferSync(false);
    events.dispatchEvent(new Event('focus'));
    events.dispatchEvent(new Event('online'));
    await vi.advanceTimersByTimeAsync(19_999);
    expect(run).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(1);
  });

  it('returns to 30 seconds for a write or a successful transfer', async () => {
    const run = start(vi.fn(async () => result));
    run.mockResolvedValueOnce(result).mockResolvedValueOnce({ ...result, Pushed: 1 });
    await vi.advanceTimersByTimeAsync(30_000);
    requestSync();
    await vi.advanceTimersByTimeAsync(29_999);
    expect(run).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(run).toHaveBeenCalledTimes(3);
  });

  it('honors Retry-After even if a local write occurs', async () => {
    const run = start(vi.fn(async () => result));
    run.mockResolvedValueOnce({ ...result, status: 'limited', retryAfter: 180 } as typeof result);
    await vi.advanceTimersByTimeAsync(30_000);
    requestSync();
    await vi.advanceTimersByTimeAsync(179_999);
    expect(run).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(2);
  });

  it('serializes work and retains one trailing run', async () => {
    let release!: () => void;
    const wait = new Promise<void>(resolve => { release = resolve; });
    const run = vi.fn(() => wait);
    const q = createQueue(run);
    q.schedule(0);
    await vi.advanceTimersByTimeAsync(1);
    q.schedule(0);
    q.schedule(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(1);
    release();
    await vi.runAllTimersAsync();
    expect(run).toHaveBeenCalledTimes(2);
    q.stop();
  });
});
