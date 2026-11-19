import { describe, expect, it } from 'vitest';
import { moveNoteInList, moveNotesInList } from '../lib/note-order';

const rows = [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }];

describe('moveNoteInList', () => {
  it.each([
    ['d', 'a', 'before', 'dabc'],
    ['a', 'c', 'after', 'bcad'],
    ['b', 'c', 'after', 'acbd'],
  ] as const)('moves %s %s %s without mutating the current rows', (source, target, placement, expected) => {
    expect(moveNoteInList(rows, source, target, placement)?.map(({ id }) => id).join('')).toBe(expected);
    expect(rows.map(({ id }) => id).join('')).toBe('abcd');
  });

  it.each([
    ['a', 'b', 'before'],
    ['b', 'a', 'after'],
    ['b', 'b', 'before'],
    ['b', 'missing', 'after'],
    ['missing', 'b', 'before'],
  ] as const)('does not save an unchanged or invalid position', (source, target, placement) => {
    expect(moveNoteInList(rows, source, target, placement)).toBeNull();
  });
});

describe('moveNotesInList', () => {
  it('keeps a group in list order rather than selection order', () => {
    expect(moveNotesInList(rows, ['c', 'a'], 'd', 'after')?.map(({ id }) => id)).toEqual(['b', 'd', 'a', 'c']);
    expect(rows.map(({ id }) => id).join('')).toBe('abcd');
  });

  it('ignores a no-op or a target in the moved group', () => {
    expect(moveNotesInList(rows, ['b', 'c'], 'd', 'before')).toBeNull();
    expect(moveNotesInList(rows, ['b', 'c'], 'c', 'after')).toBeNull();
    expect(moveNotesInList(rows, ['a', 'unknown'], 'd', 'after')).toBeNull();
  });
});
