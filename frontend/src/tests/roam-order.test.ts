import { describe, expect, it, vi } from 'vitest';
import { readRoamBookmark, seededRoamDraw, shuffledPositions } from '../lib/roam-order';

describe('roam shuffle', () => {
  it('selects a different position at each step without drawing the whole deck upfront', () => {
    const draw = vi.fn(() => 0.99);
    const positions = shuffledPositions(5, draw);
    expect(draw).not.toHaveBeenCalled();
    expect(positions.next().value).toBe(4);
    expect(draw).toHaveBeenCalledOnce();
    expect([...positions]).toEqual([0, 1, 2, 3]);
  });

  it('makes no draws for an empty deck', () => {
    const draw = vi.fn(() => 0);
    expect([...shuffledPositions(0, draw)]).toEqual([]);
    expect(draw).not.toHaveBeenCalled();
  });
});

describe('roam bookmarks', () => {
  it('recreates the entire random order from a saved seed', () => {
    const seed = 280519;
    const original = shuffledPositions(30, seededRoamDraw(seed));
    const shown = Array.from({ length: 8 }, () => original.next().value);
    const restored = [...shuffledPositions(30, seededRoamDraw(seed))];
    expect(restored).toEqual([...shown, ...original]);
    expect(new Set(restored).size).toBe(30);
  });

  it('restores a one-based card position and a zero seed', () => {
    expect(readRoamBookmark({ at: '4', seed: '0', pool: '5', card: 'card-id' })).toEqual({
      index: 3, seed: 0, pool: 5, card: 'card-id',
    });
  });

  it('drops invalid bookmark values', () => {
    const bookmark = readRoamBookmark({ at: '-1', seed: '4294967296', pool: '1.5', card: 'x'.repeat(129) });
    expect(bookmark.index).toBe(0);
    expect(bookmark.seed).toBeUndefined();
    expect(bookmark.pool).toBeUndefined();
    expect(bookmark.card).toBeUndefined();
  });
});
