export function tagOrderStorageKey(userId: string | undefined, deckId: string): string {
  return userId && deckId ? `engram:tag-order:v1:${encodeURIComponent(userId)}:${encodeURIComponent(deckId)}` : '';
}

export function readTagOrder(key: string): string[] {
  if (!key) return [];
  try {
    const value: unknown = JSON.parse(window.localStorage.getItem(key) ?? '[]');
    return Array.isArray(value) ? [...new Set(value.filter((item): item is string => typeof item === 'string'))] : [];
  } catch {
    return [];
  }
}
