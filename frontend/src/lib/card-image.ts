export interface CardImage {
  src: string;
  alt: string;
}

/** A sandbox may not make the parent fetch arbitrary authenticated application routes. */
export function cardImageURL(value: unknown, origin: string): string | null {
  if (typeof value !== 'string' || value.length > 8192) return null;
  try {
    const url = new URL(value);
    if (url.username || url.password) return null;
    if (url.origin === origin) return url.pathname.startsWith('/fm/') ? url.href : null;
    return url.protocol === 'https:' ? url.href : null;
  } catch {
    return null;
  }
}
