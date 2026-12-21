import { get } from 'svelte/store';
import { authStore } from './auth';
import { routeStore } from './router';
import { appVersion } from './version';

export function blockFrameURL() {
  const hash = document.querySelector<HTMLMetaElement>('meta[name="block-frame"]')?.content;
  return '/edit-frame/' + encodeURIComponent(hash || appVersion() || 'dev') + '?blocks=1';
}

type Slot = {
  frame: HTMLIFrameElement;
  state: 'starting' | 'ready' | 'resetting';
  timer?: number;
};

const idle: Slot[] = [];
let owner = '';
let generation = 0;

function discard(slot: Slot) {
  clearTimeout(slot.timer);
  const index = idle.indexOf(slot);
  if (index >= 0) idle.splice(index, 1);
  slot.frame.remove();
  if (!idle.length) window.removeEventListener('message', receive);
}

function receive(event: MessageEvent) {
  const slot = idle.find(s => s.frame.contentWindow === event.source);
  if (!slot) return;
  const type = event.data?.type;
  if (type === 'fallback') return discard(slot);
  if ((slot.state === 'starting' && type === 'ready') ||
      (slot.state === 'resetting' && type === 'resetDone')) {
    clearTimeout(slot.timer);
    slot.state = 'ready';
  }
}

function park(slot: Slot) {
  window.addEventListener('message', receive);
  idle.push(slot);
  slot.timer = window.setTimeout(() => discard(slot), slot.state === 'resetting' ? 2000 : 30000);
}

function clearPool() {
  generation++;
  for (const slot of [...idle]) discard(slot);
}

function move(host: HTMLElement, frame: HTMLIFrameElement) {
  (host as HTMLElement & { moveBefore(node: Node, next: Node | null): void }).moveBefore(frame, null);
}

// Never share a sandbox across accounts or decks, even after a successful reset.
let watching = false;
function watchScope() {
  if (watching) return;
  watching = true;
  authStore.subscribe(({ user }) => {
    const next = String(user?.id ?? '');
    if (next !== owner) {
      // A direct navigation may start empty frames before session resolution.
      if (owner) clearPool();
      owner = next;
    }
  });
  let deck = '';
  routeStore.subscribe(route => {
    const next = route.params.id || '';
    if (next !== deck) {
      deck = next;
      clearPool();
    }
  });
}

export function prepareFrames() {
  const supported = 'moveBefore' in document.body;
  if (supported) {
    watchScope();
    while (idle.length < 2) {
      const frame = document.createElement('iframe');
      frame.hidden = true;
      frame.setAttribute('sandbox', 'allow-scripts');
      frame.allow = 'autoplay';
      frame.src = blockFrameURL();
      park({ frame, state: 'starting' });
      document.body.append(frame);
    }
  }
  return {
    take(host: HTMLElement, detach: () => void) {
      const slot = idle.find(s => s.state === 'ready') ?? idle.find(s => s.state === 'starting');
      if (!slot) return;
      idle.splice(idle.indexOf(slot), 1);
      clearTimeout(slot.timer);
      if (!idle.length) window.removeEventListener('message', receive);
      const { frame } = slot;
      move(host, frame);
      frame.hidden = false;
      const path = get(routeStore).path;
      const lease = generation;
      let returned = false;
      // Svelte removes the subtree before action cleanup. Move the live frame on
      // the synchronous route notification, before the DOM is disconnected.
      const unsubscribe = routeStore.subscribe(route => {
        if (returned || route.path === path || lease !== generation ||
            !frame.isConnected || idle.length >= 2) return;
        detach();
        frame.hidden = true;
        frame.className = '';
        frame.removeAttribute('data-testid');
        frame.removeAttribute('title');
        frame.removeAttribute('style');
        move(document.body, frame);
        returned = true;
        slot.state = 'resetting';
        park(slot);
        frame.contentWindow?.postMessage({ type: 'resetSession' }, '*');
      });
      return { frame, ready: slot.state === 'ready', destroy() {
        unsubscribe();
        if (!returned) frame.remove();
      } };
    },
  };
}
