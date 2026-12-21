import { appVersion } from './version';

export function blockFrameURL() {
  const hash = document.querySelector<HTMLMetaElement>('meta[name="block-frame"]')?.content;
  return '/edit-frame/' + encodeURIComponent(hash || appVersion() || 'dev') + '?blocks=1';
}

// Per navigation, never recycle a frame that has received field content.
export function prepareFrames() {
  const pending: HTMLIFrameElement[] = [];
  const signals = new Map<HTMLIFrameElement, 'ready' | 'fallback'>();
  function receive(event: MessageEvent) {
    const frame = pending.find(f => f.contentWindow === event.source);
    if (frame && (event.data?.type === 'ready' || event.data?.type === 'fallback')) {
      signals.set(frame, event.data.type);
    }
  }
  // Ordinary DOM insertion reloads iframes. Only prestart where atomic moves work.
  if ('moveBefore' in document.body) {
    window.addEventListener('message', receive);
    for (let i = 0; i < 2; i++) {
      const frame = document.createElement('iframe');
      frame.hidden = true;
      frame.setAttribute('sandbox', 'allow-scripts');
      frame.allow = 'autoplay';
      frame.src = blockFrameURL();
      pending.push(frame);
      document.body.append(frame);
    }
  }
  return {
    take(host: HTMLElement) {
      const frame = pending.shift();
      if (!frame) return;
      const signal = signals.get(frame);
      signals.delete(frame);
      if (signal === 'fallback') {
        frame.remove();
        return;
      }
      (host as HTMLElement & { moveBefore(node: Node, next: Node | null): void }).moveBefore(frame, null);
      frame.hidden = false;
      return { frame, ready: signal === 'ready' };
    },
    dispose() {
      window.removeEventListener('message', receive);
      pending.splice(0).forEach(frame => frame.remove());
      signals.clear();
    },
  };
}
