import { expect, it } from 'vitest';
import { roamMediaURL } from '../lib/roam-preload';

const origin = 'http://localhost';
const base = '/fm/frame-token.signature/';

it('encodes a deck file name as one path segment', () => {
  expect(roamMediaURL(base, 'image a+?.png', origin)?.href)
    .toBe(origin + '/fm/frame-token.signature/image%20a%2B%3F.png');
});

it.each([
  ['//example.com/fm/t.s/', 'image.png'],
  ['/fm/../', 'image.png'],
  [base, '../image.png'],
  [base, '..'],
  [base, 'folder\\image.png'],
])('rejects media references outside the frame route: %s / %s', (prefix, name) => {
  expect(roamMediaURL(prefix, name, origin)).toBeNull();
});
