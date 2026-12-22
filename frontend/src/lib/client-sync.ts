import { get, writable } from 'svelte/store';
import { apiClient } from './api';
import { refreshSidebarDecks } from './components/shell/sidebar';

export type RemoteDeck = { id: string; name: string; downloaded: boolean; native: boolean };
export type DeckSyncReport = { id: string; status: string; reason?: string; pulled: number; pushed: number; conflicts: number; pending: number; skipped: number };
export type SyncResult = {
  decks: RemoteDeck[] | null; status: string; Legacy: boolean; ContentOnly: boolean;
  Pulled: number; Pushed: number; Conflicts: number; Pending?: number; Skipped?: number; reports?: DeckSyncReport[]; retryAfter?: number; selected?: string[]; address?: string;
};
const initial = { selected: [] as string[], address: '', status: 'disabled', last: '', conflicts: 0 };
export const autoState = writable(initial);
export const deckReports = writable<DeckSyncReport[]>([]);
export const desktop = typeof window !== 'undefined' && '__ENGRAM_DESKTOP__' in window;
export function syncRequest(payload: object, signal?: AbortSignal) {
  return apiClient.request<SyncResult>('/api/v1/client/sync', { method: 'POST', body: JSON.stringify(payload), signal });
}

// Coalesce bursts and keep one trailing run if edits arrive during a transfer.
export function createQueue(run: () => Promise<void>, ready: () => boolean) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let running = false, pending = false, stopped = false;
  async function drain() {
    if (stopped || running || !pending || !ready()) return;
    pending = false;
    running = true;
    try { await run(); }
    finally { running = false; if (pending && !timer && !stopped) schedule(0); }
  }
  function schedule(delay: number, preserveTimer = false) {
    if (stopped || (preserveTimer && timer !== undefined)) return;
    pending = true;
    clearTimeout(timer);
    timer = setTimeout(() => { timer = undefined; void drain(); }, delay);
  }
  return { schedule, resume: () => { if (pending && !timer) schedule(0); }, stop: () => { stopped = true; clearTimeout(timer); } };
}

let queue: ReturnType<typeof createQueue> | undefined;
let blocked = false;
let retryAt = 0;
let failures = 0;
const paused = () => ['reauthorize', 'vault_error'].includes(get(autoState).status);
export function deferSync(value: boolean) { blocked = value; if (!value) queue?.resume(); }
export function requestSync(delay = 0, preserveTimer = false) {
  if (!get(autoState).selected.length || (delay > 0 && paused()) || Date.now() < retryAt) return;
  if (get(autoState).status !== 'busy') autoState.update(s => ({...s, status: navigator.onLine ? 'pending' : 'offline'}));
  queue?.schedule(delay, preserveTimer);
}
export function configureSync(r: SyncResult) {
  retryAt = failures = 0;
  deckReports.set(r.reports ?? []);
  autoState.set({...initial, selected: r.selected ?? [], address: r.address ?? '', status: r.status});
  if (r.status === 'enabled') requestSync();
}
export function startSync() {
  const controller = new AbortController();
  const { signal } = controller;
  function retry(wait?: number) {
    const delay = wait ?? Math.min(300_000, 5000 * 2 ** failures++);
    retryAt = Date.now() + delay;
    queue?.schedule(delay);
  }
  async function execute() {
    if (!get(autoState).selected.length || paused()) return;
    autoState.update(s => ({ ...s, status: 'busy' }));
    try {
      const r = await syncRequest({action: 'auto'}, signal);
      if (signal.aborted) return;
      if (r.status === 'disabled') { configureSync(r); return; }
      const status = r.status !== 'synced' ? r.status : r.Conflicts ? 'conflicts' : r.reports?.some(d => d.status !== 'complete') ? 'pending' : 'complete';
      deckReports.set(r.reports ?? []);
      if (status === 'limited' || status === 'failed') {
        retry(status === 'limited' ? (r.retryAfter ?? 60) * 1000 : undefined);
      } else { retryAt = failures = 0; }
      autoState.update(s => ({...s, status, conflicts: r.Conflicts, last: status === 'complete' ? new Date().toLocaleString() : s.last}));
      if (r.Pulled) {
        window.dispatchEvent(new Event('engram:replica-updated'));
        void refreshSidebarDecks(apiClient, true);
      }
    } catch {
      if (!signal.aborted) {
        if (navigator.onLine) retry();
        else queue?.schedule(0);
        autoState.update(s => ({...s, status: navigator.onLine ? 'failed' : 'offline'}));
      }
    }
  }
  queue = createQueue(execute, () => !blocked && navigator.onLine);
  const wake = () => requestSync(400, true);
  window.addEventListener('pagehide', () => {
    const state = get(autoState);
    if (state.selected.length && state.status === 'pending' && navigator.onLine && !blocked && Date.now() >= retryAt) {
      void apiClient.request('/api/v1/client/sync', {method:'POST', keepalive:true, body: JSON.stringify({action:'exit'})}).catch(() => {});
    }
  }, {signal});
  window.addEventListener('online', wake, {signal});
  window.addEventListener('offline', wake, {signal});
  window.addEventListener('focus', wake, {signal});
  const interval = setInterval(wake, 300_000);
  void syncRequest({action: 'status'}, signal).then(r => {
    if (!signal.aborted) configureSync(r);
  }).catch(() => { if (!signal.aborted) autoState.set({...initial, status: 'failed'}); });
  return () => {
    controller.abort(); clearInterval(interval); queue?.stop(); queue = undefined; autoState.set(initial); deckReports.set([]);
  };
}
