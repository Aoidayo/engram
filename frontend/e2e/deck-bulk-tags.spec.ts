import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('picks existing tags in the bulk dialog and refreshes without jumping to page one', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Bulk tag options' });
  expect(deck.status).toBe(201);
  const path = '/decks/' + (deck.json as { id: string }).id;
  const endpoint = '/api/v1' + path;
  const type = await api(page, 'POST', endpoint + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note_type = (type.json as { id: string }).id;
  const made = await api(page, 'POST', endpoint + '/notes', {
    notes: Array.from({ length: 82 }, (_, i) => ({
      note_type,
      fields: { front: 'Note ' + (i + 1), back: 'Answer' },
      tags: i === 0 ? ['Indexes', 'SQL::Explain'] : [],
    })),
  });
  expect(made.json).toMatchObject({ created: 82 });
  await page.goto(path + '?page=2');
  const row = page.getByTestId(/^note-card-/).filter({ has: page.getByRole('link', { name: 'Note 82', exact: true }) });
  await row.getByRole('checkbox').click();
  const y = await page.evaluate(() => window.scrollY);
  expect(y).toBeGreaterThan(300);
  await page.getByTestId('bulk-tags-open').click();

  const modal = page.getByTestId('notes-bulk-tags-dialog');
  const input = modal.getByTestId('bulk-tag-input');
  await input.focus();
  await modal.getByRole('option', { name: 'Indexes', exact: true }).click();
  await expect(input).toHaveValue('Indexes, ');
  await input.pressSequentially('expla');
  await expect(modal.getByRole('option', { name: 'SQL › Explain' })).toBeVisible();
  await input.press('ArrowDown');
  await input.press('Enter');
  await expect(input).toHaveValue('Indexes, SQL::Explain, ');

  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const isRefresh = (url: URL) => url.pathname === endpoint + '/notes' && url.searchParams.get('page') === '2';
  await page.route(isRefresh, async (route) => {
    await gate;
    await route.continue();
  }, { times: 1 });
  const refresh = page.waitForRequest((request) => isRefresh(new URL(request.url())));
  try {
    await modal.getByTestId('bulk-add-tags').click();
    await refresh;
    await expect(modal).not.toBeVisible();
    await expect(page.getByTestId('notes-loading')).toHaveCount(0);
    await expect(row).toBeInViewport();
    await expect.poll(() => page.evaluate((oldY) => Math.abs(window.scrollY - oldY), y)).toBeLessThan(5);
  } finally {
    release();
  }
  await expect(row.getByText('Indexes', { exact: true })).toBeVisible();
  await expect(row.getByText('SQL::Explain', { exact: true })).toBeVisible();
  expect(new URL(page.url()).searchParams.get('page')).toBe('2');
  await expect.poll(() => page.evaluate((oldY) => Math.abs(window.scrollY - oldY), y)).toBeLessThan(5);
});
