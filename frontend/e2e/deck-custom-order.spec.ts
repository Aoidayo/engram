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

  await expect(page.getByTestId('notes-order-status')).not.toHaveText('Saving order…');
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

test('Shift-click selects a range and the selected cards move together in their original order', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Grouped card ordering' });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const path = `/decks/${deckId}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const initial = ['Row A', 'Row B', 'Row C', 'Row D', 'Row E', 'Row F'];
  const notes = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: initial.map((front) => ({ note_type: noteType, fields: { front, back: 'Answer' } })),
  });
  expect(notes.json).toMatchObject({ created: initial.length });
  await page.goto(path + '?lang=en');
  const rows = page.locator('[data-testid^="note-card-"]');
  const titles = rows.locator('a').filter({ hasText: /^Row [A-F]$/ });
  const row = (letter: string) => rows.filter({ hasText: `Row ${letter}` });
  const checked = (letter: string) => row(letter).getByRole('checkbox');
  await expect(titles).toHaveText(initial);

  // The entire selection cell responds, including clicks outside the small checkbox glyph.
  await row('D').getByTestId('select-note-cell').click({ position: { x: 2, y: 12 } });
  await expect(checked('D')).toBeChecked();
  // The summary outside the title must no longer navigate to the editor.
  await row('D').getByText('Answer', { exact: true }).click();
  await expect(page).toHaveURL((url) => url.pathname === path);
  await row('B').getByText('Answer', { exact: true }).click({ modifiers: ['Shift'] });
  await expect(page).toHaveURL((url) => url.pathname === path);
  await expect(rows.getByRole('checkbox', { checked: true })).toHaveCount(3);
  await expect(checked('B')).toBeChecked();
  await expect(checked('C')).toBeChecked();
  await expect(checked('D')).toBeChecked();
  await expect(checked('E')).not.toBeChecked();
  await row('C').getByRole('link', { name: 'Row C' }).click({ modifiers: ['Shift'] });
  await expect(checked('B')).not.toBeChecked();
  await expect(rows.getByRole('checkbox', { checked: true })).toHaveCount(2);
  await checked('B').click({ modifiers: ['Shift'] });
  await expect(rows.getByRole('checkbox', { checked: true })).toHaveCount(3);

  await page.evaluate(() => {
    const native = DataTransfer.prototype.setDragImage;
    DataTransfer.prototype.setDragImage = function (element, x, y) {
      if (element.hasAttribute('data-note-drag-preview')) {
        document.documentElement.dataset.dragPreviewText = Array.from(element.children, (child) => child.textContent).join('|');
      }
      return native.call(this, element, x, y);
    };
  });
  const target = (await row('E').boundingBox())!;
  const save = page.waitForResponse((res) => res.url().endsWith('/notes/reorder') && res.request().method() === 'POST');
  await row('C').getByTestId('note-order-handle').dragTo(row('E'), {
    targetPosition: { x: target.width / 2, y: target.height - 3 },
  });
  const response = await save;
  expect(response.status()).toBe(204);
  expect((response.request().postDataJSON() as { note_ids: string[] }).note_ids).toHaveLength(3);
  await expect(page.locator('html')).toHaveAttribute('data-drag-preview-text', '3 selected|Row B|Row C|Row D');
  await expect(page.locator('[data-note-drag-preview]')).toHaveCount(0);
  await expect(titles).toHaveText(['Row A', 'Row E', 'Row B', 'Row C', 'Row D', 'Row F']);
  await expect(rows.getByRole('checkbox', { checked: true })).toHaveCount(3);
  await expect(page.getByTestId('notes-order-status')).not.toHaveText('Saving order…');

  const nudge = page.waitForResponse((res) => res.url().endsWith('/notes/reorder') && res.request().method() === 'POST');
  await row('C').getByTestId('note-order-handle').press('ArrowDown');
  expect((await nudge).status()).toBe(204);
  await expect(titles).toHaveText(['Row A', 'Row E', 'Row F', 'Row B', 'Row C', 'Row D']);
  await page.reload();
  await expect(titles).toHaveText(['Row A', 'Row E', 'Row F', 'Row B', 'Row C', 'Row D']);
});

test('moves a selected group before or after a target outside the current page and filter', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Cross-page card ordering' });
  expect(deck.status).toBe(201);
  const { id: deckId } = deck.json as { id: string };
  const path = `/decks/${deckId}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const { id: noteType } = type.json as { id: string };
  const sourceTitles = ['Source first', 'Source second'];
  const fillers = Array.from({ length: 48 }, (_, index) => `Page filler ${index + 1}`);
  const destination = 'Unique distant target';
  const initial = [...sourceTitles, ...fillers, destination, 'Distant tail'];
  const created = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: initial.map((front) => ({ note_type: noteType, fields: { front, back: 'Answer' } })),
  });
  expect(created.json).toMatchObject({ created: initial.length });

  await page.goto(path + '?lang=en');
  const rows = page.locator('[data-testid^="note-card-"]');
  const titles = rows.locator('[data-note-title]');
  await expect(rows).toHaveCount(50);
  await expect(titles.filter({ hasText: destination })).toHaveCount(0);
  await page.getByTestId('filter-query-input').fill('Source');
  await expect(titles).toHaveText(sourceTitles);
  const checks = rows.getByRole('checkbox');
  await checks.nth(1).click();
  await checks.nth(0).click({ modifiers: ['Shift'] });

  const open = page.getByTestId('notes-move-open');
  const dialog = page.getByTestId('notes-move-dialog');
  const search = dialog.getByTestId('notes-move-search');
  const confirm = dialog.getByTestId('notes-move-confirm');
  const candidate = (name: string) => dialog.getByTestId('notes-move-target').filter({ hasText: name });
  await open.click();
  await expect(candidate(sourceTitles[0])).toBeDisabled();
  await expect(confirm).toBeDisabled();
  await search.fill(destination);
  await candidate(destination).click();
  await dialog.getByRole('radio', { name: 'After target' }).check();

  await page.route('**/notes/reorder', (route) => route.fulfill({ status: 500, json: {} }), { times: 1 });
  await confirm.click();
  await expect(dialog.getByRole('alert')).toHaveText("Couldn't save the custom order.");
  const saved = page.waitForResponse((res) => res.url().endsWith('/notes/reorder') && res.request().method() === 'POST');
  await confirm.click();
  expect((await saved).status()).toBe(204);
  await expect(dialog).not.toBeVisible();
  await expect(page.getByTestId('filter-query-input')).toHaveValue('Source');
  await expect(titles).toHaveText(sourceTitles);
  await expect(rows.getByRole('checkbox', { checked: true })).toHaveCount(0);

  await page.getByTestId('filter-reset-btn').click();
  await expect(titles).toHaveText([...fillers, destination, sourceTitles[0]]);
  await page.getByTestId('notes-next-page').click();
  await expect(titles).toHaveText([sourceTitles[1], 'Distant tail']);

  // Re-select both from the filtered deck and move in the opposite direction across the page boundary.
  await page.getByTestId('filter-query-input').fill('Source');
  await expect(titles).toHaveText(sourceTitles);
  await page.getByTestId('bulk-select-all').click();
  await open.click();
  await search.fill('Page filler 1');
  await dialog.getByTestId('notes-move-target').filter({ has: page.getByText('Page filler 1', { exact: true }) }).click();
  await expect(dialog.getByRole('radio', { name: 'Before target' })).toBeChecked();
  await confirm.click();
  await expect(dialog).not.toBeVisible();
  await page.getByTestId('filter-reset-btn').click();
  await expect(titles).toHaveText([...sourceTitles, ...fillers]);
});
