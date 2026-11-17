import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('dragging notes saves their custom order for the list and preview', async ({ page }) => {
  page.setDefaultTimeout(7000);
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Custom ordering' });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const path = `/decks/${deckId}`;
  const made = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(made.status).toBe(201);
  const noteType = (made.json as { id: string }).id;
  const notes = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: ['First', 'Second', 'Third'].map((front) => ({ note_type: noteType, fields: { front, back: 'Answer' } })),
  });
  expect(notes.json).toMatchObject({ created: 3 });
  await page.goto(path + '?lang=en');
  const rows = page.locator('[data-testid^="note-card-"]');
  await expect(rows.first()).toContainText('First');
  await expect(rows.last()).toContainText('Third');
  await expect(page.getByTestId('notes-sort')).toHaveText('Custom order');

  const noCSRF = await page.evaluate(async (url) => {
    const response = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    return response.status;
  }, `/api/v1${path}/notes/reorder`);
  expect(noCSRF).toBe(403);

  const first = rows.filter({ hasText: 'First' });
  const third = rows.filter({ hasText: 'Third' });
  const target = (await first.boundingBox())!;
  let releaseSave!: () => void;
  const saveGate = new Promise<void>((resolve) => { releaseSave = resolve; });
  await page.route('**/notes/reorder', async (route) => {
    await saveGate;
    await route.continue();
  }, { times: 1 });
  const saveResponse = page.waitForResponse((res) => res.url().endsWith('/notes/reorder') && res.request().method() === 'POST');
  try {
    await third.getByTestId('note-order-handle').dragTo(first, { targetPosition: { x: target.width / 2, y: 3 } });
    await expect(rows.first()).toContainText('Third');
    await expect(page.getByTestId('notes-order-status')).toHaveText('Saving order…');
  } finally {
    releaseSave();
  }
  expect((await saveResponse).status()).toBe(204);
  await expect(page.getByTestId('notes-order-status')).not.toHaveText('Saving order…');

  await page.goto(path + '?lang=en');
  await expect(rows.first()).toContainText('Third');
  await expect(rows.nth(1)).toContainText('First');
  await page.getByTestId('notes-sort').click();
  await page.getByRole('option', { name: 'Newest first' }).click();
  await expect(page).toHaveURL(/sort=created/);
  await expect(rows.first()).toContainText('Third');
  await expect(rows.nth(1)).toContainText('Second');
  await page.reload();
  await expect(rows.first()).toContainText('Third');
  await expect(page.getByTestId('note-order-handle')).toHaveCount(0);
  await page.getByTestId('deck-preview-open').click();
  await page.getByTestId('preview-back-to-deck').click();
  await expect(page.getByTestId('notes-sort')).toHaveText('Newest first');
  await expect(rows.first()).toContainText('Third');
  await page.getByTestId('notes-sort').click();
  await page.getByRole('option', { name: 'Custom order' }).click();
  await expect(rows.first()).toContainText('Third');
  await expect(rows.nth(1)).toContainText('First');

  await page.getByTestId('filter-query-input').fill('First');
  await expect(page.getByTestId('note-order-handle')).toHaveCount(0);
  await page.getByTestId('filter-reset-btn').click();
  await expect(rows).toHaveCount(3);
  await page.getByTestId('deck-preview-open').click();
  const question = page.frameLocator('iframe[data-side="question"]').locator('#qa');
  await expect(question).toHaveText('Third');
  await page.getByTestId('preview-note-next').click();
  await expect(question).toHaveText('First');

  await page.getByTestId('preview-back-to-deck').click();
  await expect(page.getByTestId('notes-sort')).toHaveText('Custom order');
  const handle = rows.first().getByTestId('note-order-handle');
  await handle.press('ArrowDown');
  await expect(rows.first()).toContainText('First');
  await expect(rows.nth(1)).toContainText('Third');
  await expect(rows.nth(1).getByTestId('note-order-handle')).toBeFocused();

  let releaseFailure!: () => void;
  const failureGate = new Promise<void>((resolve) => { releaseFailure = resolve; });
  await page.route('**/notes/reorder', async (route) => {
    await failureGate;
    await route.fulfill({ status: 500, json: {} });
  }, { times: 1 });
  const second = rows.filter({ hasText: 'Second' });
  const suspended = second.getByTestId(/^note-suspended-/);
  try {
    await handle.press('ArrowDown');
    await expect(rows.first()).toContainText('Third');
    await second.getByTestId(/^note-menu-/).click();
    await page.getByTestId(/^toggle-suspend-/).click();
    await expect(suspended).toBeVisible();
  } finally {
    releaseFailure();
  }
  await expect(page.getByText("Couldn't save the custom order.")).toBeVisible();
  await expect(rows.first()).toContainText('First');
  await expect(rows.nth(1)).toContainText('Third');
  await expect(suspended).toBeVisible();
});
