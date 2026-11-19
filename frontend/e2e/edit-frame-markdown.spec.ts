import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('previews a Markdown block in a sandbox before inserting rich text at the saved caret', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Rich text Markdown' });
  expect(deck.status).toBe(201);
  const { id: deckId } = deck.json as { id: string };
  const path = `/decks/${deckId}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note = await api(page, 'POST', `/api/v1${path}/notes`, { notes: [{
    note_type: (type.json as { id: string }).id,
    fields: { front: '<p>Before suffix</p>', back: 'Answer' },
  }] });
  expect(note.json).toMatchObject({ created: 1 });
  const list = await api(page, 'GET', `/api/v1${path}/notes`);
  const noteId = (list.json as { notes: { id: string }[] }).notes[0]!.id;
  await page.goto(`${path}/notes/${noteId}/edit`);

  const editor = page.frameLocator('iframe[src^="/edit-frame/"]').first().locator('#editor');
  const paragraph = editor.locator(':scope > p');
  await expect(paragraph).toHaveText('Before suffix');
  const setCaret = () => paragraph.evaluate((el) => {
    document.getElementById('editor')!.focus();
    const range = document.createRange();
    range.setStart(el.firstChild!, 6);
    range.collapse(true);
    const selection = document.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  const open = page.locator('[data-testid$="-insert-markdown"]').first();
  const dialog = page.locator('[data-testid$="-markdown-dialog"]:visible');
  const input = dialog.locator('textarea');
  const insert = dialog.locator('[data-testid$="-markdown-submit"]');
  const preview = dialog.frameLocator('iframe[data-side="markdown"]');

  await setCaret();
  await open.click();
  await expect(insert).toBeDisabled();
  await input.fill('**Discard this**');
  await expect(preview.locator('strong')).toHaveText('Discard this');
  await expect(editor).not.toContainText('Discard this');
  await page.keyboard.press('Escape');
  await expect(dialog).not.toBeVisible();
  await expect(paragraph).toHaveText('Before suffix');

  await setCaret();
  await open.click();
  const fence = String.fromCharCode(96).repeat(3);
  const source = ['## Inserted heading', '**Bold**', '| A | B |\n| - | - |\n| 1 | 2 |',
    `${fence}java\nint value = 42;\n${fence}`].join('\n\n');
  await input.fill(source);
  await expect(preview.locator('h2')).toHaveText('Inserted heading');
  await expect(preview.locator('td')).toHaveText(['1', '2']);
  await expect(preview.locator('code.language-java .hljs-number')).toHaveText('42');
  await expect(page.getByText('Inserted heading', { exact: true })).toHaveCount(0);

  const latestSource = source.replace('Inserted heading', 'Latest heading') + '\n\n中文原文：**保留格式**  \n第二行\n';
  await input.fill(latestSource);
  await expect(insert).toBeDisabled();
  await expect(preview.locator('h2')).toHaveText('Latest heading');
  await insert.click();
  await expect(dialog).not.toBeVisible();
  await expect(paragraph).toHaveText(['Before', 'suffix']);
  await expect(editor.locator('h2')).toHaveText('Latest heading');
  await expect(editor.locator('strong')).toHaveText(['Bold', '保留格式']);
  await expect(editor.locator('table')).toHaveCount(1);

  const save = async () => {
    const saved = page.waitForResponse((response) => response.request().method() === 'PATCH' &&
      new URL(response.url()).pathname === `/api/v1/notes/${noteId}`);
    await page.getByTestId('note-submit').click();
    expect((await saved).status()).toBe(200);
  };
  const block = editor.locator(':scope > [data-engram-markdown]');
  const reopen = async (heading: string, expectedSource: string) => {
    await block.getByRole('heading', { name: heading }).click();
    await open.click();
    await expect(input).toHaveValue(expectedSource);
    await expect(insert).toHaveText('Replace Markdown block');
    await expect(preview.getByRole('heading', { name: heading })).toBeVisible();
  };
  await expect(block).toHaveCount(1);
  await save();
  await page.reload();
  await reopen('Latest heading', latestSource);
  const revisedSource = latestSource.replace('Latest heading', 'Revised heading');
  await input.fill(revisedSource);
  await expect(preview.locator('h2')).toHaveText('Revised heading');
  await expect(block.locator('h2')).toHaveText('Latest heading');
  await insert.click();
  await expect(dialog).not.toBeVisible();
  await expect(block).toHaveCount(1);
  await expect(block.locator('h2')).toHaveText('Revised heading');
  await expect(paragraph).toHaveText(['Before', 'suffix']);
  await expect(editor.locator('pre code.language-java')).toHaveText('int value = 42;');
  await save();
  await page.reload();
  await reopen('Revised heading', revisedSource);
});
