import { afterEach, describe, expect, it, vi } from 'vitest';
import { createQueue } from '../lib/client-sync';

describe('desktop sync scheduling', () => {
  afterEach(() => { vi.useRealTimers(); });
  it('debounces writes and waits for a safe page', async () => {
    vi.useFakeTimers();
    let safe = false;
    const run = vi.fn(async () => {});
    const q = createQueue(run, () => safe);
    q.schedule(3000);
    await vi.advanceTimersByTimeAsync(2500);
    q.schedule(3000);
    await vi.advanceTimersByTimeAsync(3000);
    expect(run).not.toHaveBeenCalled();
    safe = true; q.resume();
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(1);
    q.schedule(0); q.stop();
    await vi.runAllTimersAsync();
    expect(run).toHaveBeenCalledTimes(1);
  });
  it('keeps the save debounce deadline when focus returns', async () => {
    vi.useFakeTimers();
    const run = vi.fn(async () => {});
    const q = createQueue(run, () => true);
    q.schedule(3000);
    await vi.advanceTimersByTimeAsync(500);
    q.schedule(400, true);
    await vi.advanceTimersByTimeAsync(2499);
    expect(run).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(1);
    q.stop();
  });
  it('serializes work and retains one trailing run', async () => {
    vi.useFakeTimers();
    let release!: () => void;
    const wait = new Promise<void>(resolve => { release = resolve; });
    const run = vi.fn(() => wait);
    const q = createQueue(run, () => true);
    q.schedule(0); await vi.advanceTimersByTimeAsync(1);
    q.schedule(0); q.schedule(0); await vi.advanceTimersByTimeAsync(1);
    expect(run).toHaveBeenCalledTimes(1);
    release(); await vi.runAllTimersAsync();
    expect(run).toHaveBeenCalledTimes(2);
    q.stop();
  });
});
