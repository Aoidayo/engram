import { apiClient, ApiClientError, type DeckTagOrder } from './api';

function tagOrderStorageKey(userId: string | undefined, deckId: string): string {
  return userId && deckId ? `engram:tag-order:v1:${encodeURIComponent(userId)}:${encodeURIComponent(deckId)}` : '';
}

function readTagOrder(key: string): string[] {
  if (!key) return [];
  try {
    const value: unknown = JSON.parse(window.localStorage.getItem(key) ?? '[]');
    return Array.isArray(value) ? [...new Set(value.filter((item): item is string => typeof item === 'string'))] : [];
  } catch {
    return [];
  }
}

export async function loadTagOrder(deck: string, userId: string | undefined, signal?: AbortSignal): Promise<DeckTagOrder> {
  const legacy = readTagOrder(tagOrderStorageKey(userId, deck));
  let order: DeckTagOrder;
  try {
    order = await apiClient.getDeckTagOrder(deck, signal);
  } catch (error) {
    if (error instanceof ApiClientError && error.status === 404) {
      return { tags: legacy, version: 0, can_edit: false };
    }
    throw error;
  }
  // Claim an uninitialised deck once. A different device can win this race safely.
  if (order.version !== 0 || !order.can_edit || order.conflict || !legacy.length) return order;
  try {
    return await apiClient.putDeckTagOrder(deck, { tags: legacy, expected_version: 0 }, signal);
  } catch (error) {
    if (error instanceof ApiClientError && error.status === 409) return apiClient.getDeckTagOrder(deck, signal);
    throw error;
  }
}
