import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('the deck list and detail show the same two-decimal download size', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Deck size display' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const endpoint = `**/api/v1/decks/${id}/preview/cards?size_only=1`;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route(endpoint, async (route) => {
    await gate;
    await route.fulfill({ json: { gzip_bytes: 13_050, media_bytes: 1_200_000 } });
  });
  await page.goto('/decks');
  await expect(page.getByTestId('decks-list').getByRole('link', { name: 'Deck size display' })).toBeVisible();
  const size = page.getByTestId(`deck-download-size-${id}`);
  await expect(size).toHaveText('—');
  release();
  await expect(size).toHaveText('1.21 MB');
  await page.getByTestId('decks-list').getByRole('link', { name: 'Deck size display' }).click();
  await expect(page.getByTestId('deck-detail-download-size')).toHaveText('1.21 MB');
});
