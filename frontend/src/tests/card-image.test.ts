import { describe, expect, it } from 'vitest';
import { cardImageURL } from '../lib/card-image';

describe('cardImageURL', () => {
  it.each([
    ['http://localhost/fm/signed/photo.png', true],
    ['https://example.com/image.png', true],
    ['http://localhost/api/v1/auth/session', false],
    ['http://localhost/fm/signed/../../setup', false],
    ['https://user:CHANGE_ME@example.com/image.png', false],
    ['http://example.com/image.png', false],
    ['javascript:alert(1)', false],
    ['data:image/svg+xml,example', false],
  ] as const)('checks the preview source boundary for %s', (url, supported) => {
    expect(cardImageURL(url, 'http://localhost')).toBe(supported ? url : null);
  });
});
