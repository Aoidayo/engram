/** Preload only the deck media route; stored card HTML does not decide what the parent fetches. */
export function roamMediaURL(base: string, name: string, origin: string): URL | null {
  if (!/^\/fm\/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\/$/.test(base) || !name || name === '.' || name === '..' || /[/\\]/.test(name)) return null;
  return new URL(base + encodeURIComponent(name), origin);
}

/** Streams the whole response into the browser's HTTP cache without retaining a copy in JavaScript. */
export async function preloadRoamMedia(url: URL, signal: AbortSignal, revalidate: boolean): Promise<void> {
  const response = await fetch(url, { cache: revalidate ? 'reload' : 'force-cache', credentials: 'omit', redirect: 'error', signal });
  if (!response.ok || !response.body) throw new Error('Media preload failed');
  const reader = response.body.getReader();
  try {
    while (!(await reader.read()).done) { /* Drain the response without accumulating chunks. */ }
  } finally {
    reader.releaseLock();
  }
}
