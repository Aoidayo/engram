import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('inserts a new card above or below a target and never appends when the target is gone', async ({ page }) => {
  await signIn(page);
  const { json: deck } = await api(page, 'POST', '/api/v1/decks', { name: 'Relative creation' });
  const path = '/decks/' + (deck as { id: string }).id;
  const endpoint = '/api/v1' + path;
  const type = await api(page, 'POST', endpoint + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note_type = (type.json as { id: string }).id;
  const made = await api(page, 'POST', endpoint + '/notes', {
    notes: ['First', 'Target', 'Last'].map((front) => ({ note_type, fields: { front, back: 'Answer' } })),
  });
  expect(made.json).toMatchObject({ created: 3 });
  await page.goto(path + '?sort=created');
  const rows = page.getByTestId(/^note-card-/);
  const titles = rows.locator('[data-note-title]');
  const target = rows.filter({ has: page.getByText('Target', { exact: true }) });
  const create = async (placement: 'before' | 'after', text: string) => {
    await target.getByTestId(/^note-menu-/).click();
    await page.getByTestId(new RegExp('^insert-note-' + placement + '-')).click();
    await page.getByTestId('note-editor-mode-markdown').click();
    await page.getByTestId('note-field-front-markdown').fill(text);
    await page.getByTestId('note-field-back-markdown').fill('Answer');
    await page.getByTestId('note-submit').click();
    await expect(page).toHaveURL((url) => url.pathname === path && !url.searchParams.has('sort'));
  };
  await create('before', 'Above');
  await expect(titles).toHaveText(['First', 'Above', 'Target', 'Last']);
  await create('after', 'Below');
  await expect(titles).toHaveText(['First', 'Above', 'Target', 'Below', 'Last']);
  await page.reload();
  await expect(titles).toHaveText(['First', 'Above', 'Target', 'Below', 'Last']);

  const refused = await api(page, 'POST', endpoint + '/notes', {
    notes: [{ note_type, fields: { front: 'Do not append', back: 'Answer' }, position: { target_id: 'missing', placement: 'after' } }],
  });
  expect(refused.json).toMatchObject({ created: 0, errors: [{ index: 0, reason: 'not_found' }] });
  await page.reload();
  await expect(titles).toHaveText(['First', 'Above', 'Target', 'Below', 'Last']);
});
