import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('block frames start during metadata fetch and receive only the validated fields', async ({ page }) => {
  await signIn(page);
  const deck = (await api(page, 'POST', '/api/v1/decks', { name: 'Block startup' })).json as { id: string };
  const path = '/decks/' + deck.id;
  const endpoint = '/api/v1' + path;
  const type = (await api(page, 'POST', endpoint + '/note-types', { stock_id: 'engram:basic' })).json as { id: string };
  await api(page, 'POST', endpoint + '/notes', {
    notes: [{ note_type: type.id, fields: { front: 'Question', back: 'Answer' } }],
  });
  const list = (await api(page, 'GET', endpoint + '/notes')).json as { notes: { id: string }[] };
  const id = list.notes[0]!.id;
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route('**' + endpoint + '/note-types*', async route => {
    await gate;
    await route.continue();
  });
  const note = page.waitForRequest(req => req.url().includes('/api/v1/notes/' + id), { timeout: 5000 });
  await page.goto(path + '/notes/' + id + '/edit', { waitUntil: 'domcontentloaded' });
  try {
    await note;
    await expect(page.locator('iframe[hidden][src*="blocks=1"]')).toHaveCount(2);
  } finally {
    release();
  }
  for (const [key, text] of [['front', 'Question'], ['back', 'Answer']]) {
    const field = page.getByTestId('note-field-' + key);
    await expect(field).toBeVisible();
    await expect(field.contentFrame().locator('.ProseMirror')).toHaveText(text!);
  }
  await page.goto(path + '/notes/new');
  await expect(page.getByTestId('note-field-front').contentFrame().locator('.ProseMirror')).toHaveText('');
});
