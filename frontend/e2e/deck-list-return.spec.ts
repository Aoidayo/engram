import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('returns from the note editor to the same scroll position on a filtered deck page', async ({ page }) => {
  await signIn(page);
  const name = 'Return to reading position';
  const created = await api(page, 'POST', '/api/v1/decks', { name });
  expect(created.status).toBe(201);
  const { id } = created.json as { id: string };
  const path = `/decks/${id}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const { id: noteType } = type.json as { id: string };
  const notes = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: Array.from({ length: 82 }, (_, index) => ({
      note_type: noteType, fields: { front: `Position card ${index + 1}`, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 82 });

  // Hold the deck response so the loading heading can be checked before the real name arrives.
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/api/v1/decks', async (route) => {
    await gate;
    await route.continue();
  });
  await page.goto(`${path}?lang=en&q=Position&page=2`);
  const title = page.getByTestId('deck-title');
  try {
    await expect(page.getByTestId('notes-loading')).toBeVisible();
    await expect(title).toHaveText('Deck');
  } finally {
    release();
  }
  await expect(title).toHaveText(name);
  await page.unroute('**/api/v1/decks');

  const last = page.locator('[data-testid^="note-card-"]').last();
  const assertRestored = async (y: number) => {
    await expect(last).toBeInViewport();
    await expect.poll(() => page.evaluate((expected) => Math.abs(window.scrollY - expected), y)).toBeLessThan(5);
    const url = new URL(page.url());
    expect(url.pathname).toBe(path);
    expect(url.searchParams.get('page')).toBe('2');
    expect(url.searchParams.get('q')).toBe('Position');
    expect(url.searchParams.has('return_scroll')).toBe(false);
  };

  await expect(last.getByText('Position card 82', { exact: true })).toBeVisible();
  await last.scrollIntoViewIfNeeded();
  const y = await page.evaluate(() => window.scrollY);
  expect(y).toBeGreaterThan(400);
  await last.getByRole('link', { name: 'Position card 82' }).click();
  const notesRoute = `**/api/v1${path}/notes?*`;
  let releaseRefresh!: () => void;
  const refresh = new Promise<void>((resolve) => { releaseRefresh = resolve; });
  await page.route(notesRoute, async (route) => {
    await refresh;
    await route.continue();
  }, { times: 1 });
  const refreshing = page.waitForRequest((request) => new URL(request.url()).pathname === `/api/v1${path}/notes`);
  try {
    await page.getByTestId('note-edit-back').click();
    await refreshing;
    await assertRestored(y);
    await expect(page.getByTestId('notes-loading')).toHaveCount(0);
  } finally {
    releaseRefresh();
  }

  await last.hover();
  await last.getByTestId(/^edit-note-/).click();
  await expect(page).toHaveURL(/\/edit\?/);
  await page.goBack();
  await assertRestored(y);
});
