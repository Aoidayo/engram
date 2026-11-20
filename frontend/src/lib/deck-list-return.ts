import type { Deck, DeckQueueCount, Note } from './api';

export interface DeckListSnapshot {
  deck: Deck;
  notes: Note[];
  total: number;
  progress: DeckQueueCount | null;
  fieldOrder: Record<string, string[]>;
}

/** Keep just the last list in this tab, tied to the account and its exact paging/filter state. */
let last: { user: string; address: string; snapshot: DeckListSnapshot } | null = null;

export function rememberDeckList(user: string, address: string, snapshot: DeckListSnapshot): void {
  last = { user, address, snapshot };
}

export function recallDeckList(user: string, address: string): DeckListSnapshot | null {
  return last?.user === user && last.address === address ? last.snapshot : null;
}
