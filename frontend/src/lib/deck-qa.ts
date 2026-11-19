import type { DeckPreviewCard } from './api';
import { htmlToText } from './format';

export type QaItem = { card: DeckPreviewCard; question: string; richQuestion: boolean };
export type QaSection = { id: string; label: string; depth: number; cards: QaItem[] };
type Branch = { path: string; label: string; cards: QaItem[]; children: Map<string, Branch> };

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
  const roots = new Map<string, Branch>();
  const untagged: QaItem[] = [];
  for (const card of cards) {
    const html = card.front.html;
    const question = htmlToText(html).replace(/^Q\s*[:：]\s*/i, '');
    const item: QaItem = {
      card,
      question,
      richQuestion: !question || /<(img|audio|video|table|pre|code|svg|math)\b|\[sound:|\\[([]/i.test(html),
    };
    const parts = mainTag(card.tags ?? []);
    let children = roots;
    let branch: Branch | undefined;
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
  const ordered = (branches: Map<string, Branch>) => [...branches.values()].sort((a, b) =>
    (ranks.get(a.path) ?? order.length) - (ranks.get(b.path) ?? order.length)
    || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  const sections: QaSection[] = [];
  const stack = ordered(roots).reverse().map((branch) => ({ branch, depth: 0 }));
  while (stack.length) {
    const { branch, depth } = stack.pop()!;
    sections.push({ id: `tag-${branch.path}`, label: branch.label, depth, cards: branch.cards });
    for (const child of ordered(branch.children).reverse()) stack.push({ branch: child, depth: depth + 1 });
  }
  if (untagged.length) sections.push({ id: 'qa-untagged', label: '', depth: 0, cards: untagged });
  return sections;
}
