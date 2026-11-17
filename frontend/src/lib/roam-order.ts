/** Draws a lazy Fisher–Yates permutation so opening a large deck does not allocate the full order. */
export function* shuffledPositions(total: number, draw: () => number = Math.random): Generator<number, void> {
  const swaps = new Map<number, number>();
  for (let i = 0; i < total; i++) {
    const chosen = i + Math.floor(draw() * (total - i));
    const position = swaps.get(chosen) ?? chosen;
    if (chosen !== i) swaps.set(chosen, swaps.get(i) ?? i);
    swaps.delete(i);
    yield position;
  }
}

const UINT32_RANGE = 2 ** 32;

export interface RoamBookmark {
  index: number;
  seed?: number;
  pool?: number;
  card?: string;
}

function unsignedInteger(value: string | undefined): number | undefined {
  if (value === undefined || !/^\d+$/.test(value)) return undefined;
  const number = Number(value);
  return Number.isSafeInteger(number) ? number : undefined;
}

export function readRoamBookmark(query: Record<string, string>): RoamBookmark {
  const position = unsignedInteger(query.at);
  const seed = unsignedInteger(query.seed);
  const pool = unsignedInteger(query.pool);
  return {
    index: position && position > 0 ? position - 1 : 0,
    seed: seed !== undefined && seed < UINT32_RANGE ? seed : undefined,
    pool: pool && pool > 0 ? pool : undefined,
    card: query.card && query.card.length <= 128 ? query.card : undefined,
  };
}

export function newRoamSeed(): number {
  return Math.floor(Math.random() * UINT32_RANGE);
}

/** Replays a session's draws without keeping the entire permutation in the address or editor. */
export function seededRoamDraw(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return state / UINT32_RANGE;
  };
}
