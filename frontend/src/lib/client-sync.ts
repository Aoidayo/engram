import { get, writable } from 'svelte/store';
import { apiClient, ApiClientError } from './api';
import { refreshSidebarDecks } from './components/shell/sidebar';

export type RemoteDeck = { id: string; name: string; downloaded: boolean; native: boolean; local_id?: string };
export type SyncMode = 'auto' | 'manual';
export type DeckSyncReport = { id: string; mode?: SyncMode; local_id?: string; last_success?: string; finished_at?: string; status: string; reason?: string; pulled: number; pushed: number; conflicts: number; pending: number; skipped: number };
export type SyncResult = {
  decks: RemoteDeck[] | null; status: string; Legacy: boolean; ContentOnly: boolean;
  Pulled: number; Pushed: number; Conflicts: number; Pending?: number; Skipped?: number; reports?: DeckSyncReport[]; retryAfter?: number; selected?: string[]; address?: string; local_changes?: Record<string, boolean>;
};
const initial = { selected: [] as string[], address: '', status: 'disabled', last: '', conflicts: 0 };
export const autoState = writable(initial);
export const localSyncChanges = writable<Record<string, boolean>>({});
export const deckReports = writable<DeckSyncReport[]>([]);
export const replicaDecks = writable<RemoteDeck[]>([]);
export const manualSyncTargets = writable<string[]>([]);
export function isWailsClient() {
  return typeof window !== 'undefined' && 'wails' in window;
}
export function isDesktopClient() {
  return typeof window !== 'undefined' && ('__ENGRAM_DESKTOP__' in window || isWailsClient());
}
export const desktop = isDesktopClient();
export function syncRequest(payload: object, signal?: AbortSignal) {
  return apiClient.request<SyncResult>('/api/v1/client/sync', { method: 'POST', body: JSON.stringify(payload), signal });
}

export function rememberReplicas(decks: RemoteDeck[] | null) {
  if (Array.isArray(decks)) replicaDecks.set(decks.filter(deck => deck.downloaded && deck.local_id));
}

function updateDeckReports(reports: DeckSyncReport[]) {
  deckReports.update(previous => [
    ...previous.filter(old => !reports.some(report => report.id === old.id && (report.mode ?? 'auto') === (old.mode ?? 'auto'))),
    ...reports,
  ]);
}

function recordRequestFailure(targets: string[], mode: SyncMode, reason: string) {
  const known = get(deckReports);
  updateDeckReports(targets.map(id => ({
    ...known.find(report => report.id === id && (report.mode ?? 'auto') === mode),
    id, mode, pulled: 0, pushed: 0, conflicts: 0, pending: 0, skipped: 0,
    status: 'failed', reason, finished_at: new Date().toISOString(),
  })));
}

function requestFailureReason(error: unknown) {
  if (!navigator.onLine) return 'offline';
  if (error instanceof ApiClientError && error.status === 409) return 'busy';
  return 'failed';
}

function refreshAfterPull(result: SyncResult) {
  if (!result.Pulled) return;
  window.dispatchEvent(new Event('engram:replica-updated'));
  void refreshSidebarDecks(apiClient, true);
}

export async function runManualSync(targets: string[]): Promise<SyncResult> {
  if (get(manualSyncTargets).length || get(autoState).status === 'busy') {
    throw new Error('sync already running');
  }
  manualSyncTargets.set(targets);
  try {
    const result = await syncRequest({ action: 'manual', selected: targets });
    rememberReplicas(result.decks);
    applyLocalChanges(result);
    if (!result.reports?.length && result.status !== 'synced') {
      recordRequestFailure(targets, 'manual', result.status === 'vault_error' ? 'vault_error' : 'unavailable');
    } else {
      updateDeckReports((result.reports ?? []).map(report => ({ ...report, mode: 'manual' })));
    }
    refreshAfterPull(result);
    return result;
  } catch (error) {
    recordRequestFailure(targets, 'manual', requestFailureReason(error));
    throw error;
  } finally {
    manualSyncTargets.set([]);
  }
}

// Keep one timer and serialize transfers even when a write arrives during a run.
export function createQueue(run: () => Promise<void>) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let due: number | undefined;
  let running = false;
  let stopped = false;
  function arm() {
    clearTimeout(timer);
    if (stopped || running || due === undefined) return;
    timer = setTimeout(async () => {
      due = undefined;
      running = true;
      try { await run(); }
      finally { running = false; arm(); }
    }, Math.max(0, due - Date.now()));
  }
  function cancel() { due = undefined; clearTimeout(timer); }
  return {
    schedule(delay: number, keepEarlier = false) {
      const next = Date.now() + delay;
      if (keepEarlier && due !== undefined && due <= next) return;
      due = next;
      arm();
    },
    cancel,
    stop() { stopped = true; cancel(); },
  };
}

const baseDelay = 30_000;
const maxDelay = 300_000;
let queue: ReturnType<typeof createQueue> | undefined;
let blocked = false;
let retryAt = 0;
let delay = baseDelay;
let configuration = 0;
let localCheck = 0;
function applyLocalChanges(result: SyncResult) {
  localCheck++;
  localSyncChanges.set(result.local_changes ?? {});
}

function refreshLocalChanges() {
  if (!get(autoState).address) return;
  const requested = ++localCheck;
  // Status reads the private local profile and edit counters without contacting the server.
  void syncRequest({ action: 'status' }).then(result => {
    if (localCheck === requested && result.address === get(autoState).address) applyLocalChanges(result);
  }).catch(() => {});
}
const paused = () => ['reauthorize', 'vault_error'].includes(get(autoState).status);
export function deferSync(value: boolean) { blocked = value; }
export function requestSync() {
  refreshLocalChanges();
  if (!get(autoState).selected.length || paused() || Date.now() < retryAt) return;
  delay = baseDelay;
  queue?.schedule(baseDelay, true);
  if (['enabled', 'complete'].includes(get(autoState).status)) {
    autoState.update(s => ({ ...s, status: navigator.onLine ? 'pending' : 'offline' }));
  }
}

export function configureSync(r: SyncResult) {
  configuration++;
  queue?.cancel();
  retryAt = 0;
  delay = baseDelay;
  if (!r.address || r.address !== get(autoState).address) replicaDecks.set([]);
  deckReports.set(r.reports ?? []);
  applyLocalChanges(r);
  const replicas = new Map(get(replicaDecks).map(deck => [deck.id, deck]));
  for (const report of [...(r.reports ?? [])].reverse()) {
    if (report.local_id && !replicas.has(report.id)) {
      replicas.set(report.id, { id: report.id, local_id: report.local_id, name: '', downloaded: true, native: true });
    }
  }
  replicaDecks.set([...replicas.values()]);
  const last = (r.reports ?? []).reduce((latest, report) => {
    return (report.mode ?? 'auto') === 'auto' && report.last_success && report.last_success > latest ? report.last_success : latest;
  }, '');
  autoState.set({ ...initial, selected: r.selected ?? [], address: r.address ?? '', status: r.status, last: last ? new Date(last).toLocaleString() : '' });
  if (r.status === 'enabled') queue?.schedule(baseDelay);
}

export function startSync() {
  const controller = new AbortController();
  const { signal } = controller;
  function scheduleNext(changed: boolean, retryAfter?: number) {
    delay = changed ? baseDelay : Math.min(maxDelay, delay * 2);
    if (retryAfter !== undefined) {
      const wait = Math.max(delay, retryAfter * 1000);
      retryAt = Date.now() + wait;
      queue?.schedule(wait);
    } else {
      retryAt = 0;
      queue?.schedule(delay, true);
    }
  }
  async function execute() {
    const { selected } = get(autoState);
    if (!selected.length || paused()) return;
    if (blocked || get(manualSyncTargets).length || !navigator.onLine) {
      if (!navigator.onLine) autoState.update(s => ({ ...s, status: 'offline' }));
      queue?.schedule(delay);
      return;
    }
    const current = configuration;
    autoState.update(s => ({ ...s, status: 'busy' }));
    try {
      const r = await syncRequest({ action: 'auto' }, signal);
      if (signal.aborted || current !== configuration) return;
      rememberReplicas(r.decks);
      if (r.status === 'disabled' || r.status === 'connected') { configureSync(r); return; }
      const status = r.status !== 'synced' ? r.status : r.Conflicts ? 'conflicts' : r.reports?.some(d => d.status !== 'complete') ? 'pending' : 'complete';
      updateDeckReports(r.reports ?? []);
      applyLocalChanges(r);
      const last = r.reports?.reduce((latest, report) => report.status === 'complete' && report.last_success && report.last_success > latest ? report.last_success : latest, '');
      autoState.update(s => ({ ...s, selected: r.selected ?? s.selected, status, conflicts: r.Conflicts, last: last ? new Date(last).toLocaleString() : s.last }));
      if (!paused()) scheduleNext(Boolean(r.Pulled || r.Pushed) && r.status === 'synced', status === 'limited' ? r.retryAfter ?? 60 : undefined);
      refreshAfterPull(r);
    } catch (error) {
      if (signal.aborted || current !== configuration) return;
      recordRequestFailure(selected, 'auto', requestFailureReason(error));
      autoState.update(s => ({ ...s, status: navigator.onLine ? 'failed' : 'offline' }));
      scheduleNext(false);
    }
  }
  queue = createQueue(execute);
  window.addEventListener('offline', () => {
    if (get(autoState).selected.length && !paused() && get(autoState).status !== 'busy') {
      autoState.update(s => ({ ...s, status: 'offline' }));
    }
  }, { signal });
  window.addEventListener('pagehide', () => {
    const state = get(autoState);
    if (state.selected.length && state.status === 'pending' && navigator.onLine && !blocked && !get(manualSyncTargets).length && Date.now() >= retryAt) {
      void apiClient.request('/api/v1/client/sync', { method: 'POST', keepalive: true, body: JSON.stringify({ action: 'exit' }) }).catch(() => {});
    }
  }, { signal });
  const current = configuration;
  void syncRequest({ action: 'status' }, signal).then(r => {
    if (signal.aborted || current !== configuration) return;
    configureSync(r);
    if (r.address && navigator.onLine) {
      const loaded = configuration;
      // Listing bindings restores manual actions before the first scheduled transfer.
      void syncRequest({ action: 'saved' }, signal).then(list => {
        if (!signal.aborted && loaded === configuration && get(autoState).status !== 'busy') rememberReplicas(list.decks);
      }).catch(() => {});
    }
  }).catch(() => {
    if (!signal.aborted && current === configuration) autoState.set({ ...initial, status: 'failed' });
  });
  return () => {
    controller.abort(); queue?.stop(); queue = undefined; autoState.set(initial); deckReports.set([]); replicaDecks.set([]);
    localCheck++; localSyncChanges.set({});
  };
}
