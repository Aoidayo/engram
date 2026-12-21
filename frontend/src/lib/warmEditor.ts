// Populate the HTTP cache without evaluating frame code in the application.
let started = false;
export function warmEditor(idle: boolean) {
  if (started) return;
  const connection = (navigator as Navigator & {
    connection?: { saveData?: boolean; effectiveType?: string };
  }).connection;
  if (idle && (connection?.saveData || connection?.effectiveType?.includes('2g'))) return;

  function start() {
    if (started) return;
    const files = document.querySelector<HTMLMetaElement>('meta[name="editor-assets"]')?.content;
    if (!files) return;
    started = true;
    for (const file of files.split(' ')) {
      const link = document.createElement('link');
      link.rel = 'preload';
      link.as = file.endsWith('.css') ? 'style' : 'script';
      link.crossOrigin = 'anonymous';
      link.fetchPriority = idle ? 'low' : 'auto';
      link.href = '/' + file;
      link.onerror = () => { started = false; link.remove(); };
      document.head.append(link);
    }
  }

  if (!idle) return start();
  if (typeof requestIdleCallback === 'function') {
    const id = requestIdleCallback(start, { timeout: 1200 });
    return () => cancelIdleCallback(id);
  }
  const id = window.setTimeout(start, 400);
  return () => window.clearTimeout(id);
}
