export type NotePlacement = 'before' | 'after';

/** Returns the reordered rows, or null when the requested drop would not change their order. */
export function moveNoteInList<T extends { id: string }>(
  rows: readonly T[],
  sourceId: string,
  targetId: string,
  placement: NotePlacement,
): T[] | null {
  return moveNotesInList(rows, [sourceId], targetId, placement);
}

/** Insert the selected rows as a group, keeping their order in the original list. */
export function moveNotesInList<T extends { id: string }>(
  rows: readonly T[],
  sourceIds: readonly string[],
  targetId: string,
  placement: NotePlacement,
): T[] | null {
  const selected = new Set(sourceIds);
  if (!selected.size || selected.has(targetId)) return null;
  const group: T[] = [];
  const rest: T[] = [];
  for (const row of rows) (selected.has(row.id) ? group : rest).push(row);
  const to = rest.findIndex(({ id }) => id === targetId);
  if (to < 0 || group.length !== selected.size) return null;
  rest.splice(to + (placement === 'after' ? 1 : 0), 0, ...group);
  return rest.every((row, index) => row.id === rows[index]?.id) ? null : rest;
}
