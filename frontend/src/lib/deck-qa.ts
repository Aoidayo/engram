import type { DeckPreviewCard } from './api';
import { htmlToText } from './format';

export type QaItem = { card: DeckPreviewCard; question: string };
export type QaSection<T = QaItem> = { id: string; label: string; depth: number; cards: T[] };
type Branch<T> = { path: string; label: string; cards: T[]; children: Map<string, Branch<T>> };

function mainTag(tags: readonly string[]): string[] {
  let chosen: string[] = [];
  for (const tag of tags) {
    const parts = tag.split('::');
    // Preserve legacy malformed paths as single labels. In a tie the first tag on the note wins.
    const path = parts.every((part) => part.trim()) ? parts : [tag];
    if (tag.trim() && path.length > chosen.length) chosen = path;
  }
  return chosen;
}

/** A card appears once, under its most specific tag; each section retains the server's card order. */
export function qaSections(cards: readonly DeckPreviewCard[], order: readonly string[]): QaSection[] {
  return qaTagSections(cards.map(card => ({
    card,
    question: htmlToText(card.front.html).replace(/^Q\s*[:：]\s*/i, ''),
  })), order, item => item.card.tags ?? []);
}

export function qaTagSections<T>(items: readonly T[], order: readonly string[], tagsOf: (item: T) => readonly string[]): QaSection<T>[] {
  const roots = new Map<string, Branch<T>>();
  const untagged: T[] = [];
  for (const item of items) {
    const parts = mainTag(tagsOf(item));
    let children = roots;
    let branch: Branch<T> | undefined;
    for (const [index, label] of parts.entries()) {
      const path = parts.slice(0, index + 1).join('::');
      branch = children.get(path);
      if (!branch) {
        branch = { path, label, cards: [], children: new Map() };
        children.set(path, branch);
      }
      children = branch.children;
    }
    if (branch) branch.cards.push(item);
    else untagged.push(item);
  }
  const ranks = new Map(order.map((tag, index) => [tag, index]));
  const ordered = (branches: Map<string, Branch<T>>) => [...branches.values()].sort((a, b) =>
    (ranks.get(a.path) ?? order.length) - (ranks.get(b.path) ?? order.length)
    || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  const sections: QaSection<T>[] = [];
  const stack = ordered(roots).reverse().map((branch) => ({ branch, depth: 0 }));
  while (stack.length) {
    const { branch, depth } = stack.pop()!;
    sections.push({ id: `tag-${branch.path}`, label: branch.label, depth, cards: branch.cards });
    for (const child of ordered(branch.children).reverse()) stack.push({ branch: child, depth: depth + 1 });
  }
  if (untagged.length) sections.push({ id: 'qa-untagged', label: '', depth: 0, cards: untagged });
  return sections;
}
