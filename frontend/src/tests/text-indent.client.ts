import { describe, expect, it } from 'vitest';
import { indentText } from '../lib/text-indent';

describe('editor indentation', () => {
  it('inserts spaces at a collapsed caret', () => {
    expect(indentText('abc', 1, 1, false)).toEqual({ value: 'a    bc', start: 5, end: 5 });
  });

  it('moves whole selected lines but leaves a following line whose first character is not selected', () => {
    const source = 'first\nsecond\nthird';
    const next = indentText(source, 2, 13, false);
    expect(next).toEqual({ value: '    first\n    second\nthird', start: 6, end: 21 });
    expect(indentText(next.value, next.start, next.end, true)).toEqual({ value: source, start: 2, end: 13 });
  });

  it('outdents an existing tab or at most four leading spaces without moving the selection outside the line', () => {
    expect(indentText('\tfirst\n      second', 0, 19, true)).toEqual({ value: 'first\n  second', start: 0, end: 14 });
    expect(indentText('  x', 1, 1, true)).toEqual({ value: 'x', start: 0, end: 0 });
    expect(indentText('x', 1, 1, true)).toEqual({ value: 'x', start: 1, end: 1 });
  });
});
