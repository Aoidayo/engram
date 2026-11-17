export type NotePlacement = 'before' | 'after';

/** Returns the reordered rows, or null when the requested drop would not change their order. */
export function moveNoteInList<T extends { id: string }>(
  rows: readonly T[],
  sourceId: string,
  targetId: string,
  placement: NotePlacement,
): T[] | null {
  const from = rows.findIndex(({ id }) => id === sourceId);
  const target = rows.findIndex(({ id }) => id === targetId);
  if (from < 0 || target < 0 || from === target) return null;

  const to = target - (from < target ? 1 : 0) + (placement === 'after' ? 1 : 0);
  if (from === to) return null;

  const reordered = [...rows];
  const [source] = reordered.splice(from, 1);
  reordered.splice(to, 0, source!);
  return reordered;
}
