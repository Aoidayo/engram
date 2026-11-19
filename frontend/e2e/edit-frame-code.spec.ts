import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('the rich editor inserts and edits highlighted code blocks and keeps Tab in the editor', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 950 });
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Rich text code' });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const type = await api(page, 'POST', `/api/v1/decks/${deckId}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note = await api(page, 'POST', `/api/v1/decks/${deckId}/notes`, { notes: [{
    note_type: (type.json as { id: string }).id,
    fields: { front: '<p>Before suffix</p><p>Second paragraph</p>', back: 'Answer' },
  }] });
  expect(note.json).toMatchObject({ created: 1 });
  const list = await api(page, 'GET', `/api/v1/decks/${deckId}/notes`);
  const noteId = (list.json as { notes: { id: string }[] }).notes[0]!.id;
  const edit = `/decks/${deckId}/notes/${noteId}/edit`;
  await page.goto(edit);

  const highlight = page.locator('[data-testid$="-highlight"]').first();
  const textColor = page.locator('[data-testid$="-text-color"]').first();
  const bullets = page.locator('[data-testid$="-format-bullet"]').first();
  await expect(highlight).toBeAttached();
  for (const input of [textColor, highlight]) {
    const { hit, button } = await input.evaluate((node) => ({
      hit: node.getBoundingClientRect().toJSON(),
      button: node.parentElement!.getBoundingClientRect().toJSON(),
    }));
    expect(hit).toMatchObject({ x: button.x, y: button.y, width: button.width, height: button.height });
  }
  await bullets.hover({ position: { x: 2, y: 12 } });
  expect(await bullets.evaluate((button) => button.matches(':hover'))).toBe(true);
  expect(await highlight.evaluate((input) => input.parentElement!.matches(':hover'))).toBe(false);

  const editor = page.frameLocator('iframe[src^="/edit-frame/"]').first().locator('#editor');
  const paragraphs = editor.locator('p');
  await expect(paragraphs).toHaveText(['Before suffix', 'Second paragraph']);
  await editor.evaluate((root) => {
    root.focus();
    const [a, b] = root.querySelectorAll('p');
    const range = document.createRange();
    range.setStart(a!.firstChild!, 1);
    range.setEnd(b!.firstChild!, 6);
    const selection = document.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  await page.keyboard.press('Tab');
  await expect(editor).toBeFocused();
  await expect(paragraphs.first()).toHaveCSS('margin-left', '40px');
  await expect(paragraphs.last()).toHaveCSS('margin-left', '40px');
  await page.keyboard.press('Shift+Tab');
  await expect(editor).toBeFocused();
  await expect(paragraphs.first()).toHaveCSS('margin-left', '0px');
  await expect(paragraphs.last()).toHaveCSS('margin-left', '0px');

  await paragraphs.first().evaluate((el) => {
    const range = document.createRange();
    range.setStart(el.firstChild!, 6);
    range.collapse(true);
    const selection = document.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  const toolbarButton = page.locator('[data-testid$="-insert-code"]').first();
  await toolbarButton.click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  const language = dialog.locator('select');
  const text = dialog.locator('textarea');
  await language.selectOption('java');
  const sample = 'if (x < 4) {\nSystem.out.println("<em>");\n}';
  await text.fill(sample);
  await text.selectText();
  await text.press('Tab');
  await expect(text).toBeFocused();
  await expect(text).toHaveValue(sample.split('\n').map((line) => '    ' + line).join('\n'));
  await text.press('Shift+Tab');
  await expect(text).toBeFocused();
  await expect(text).toHaveValue(sample);
  await dialog.locator('[data-testid$="-code-submit"]').click();

  const code = editor.locator(':scope > pre > code.language-java');
  await expect(code).toBeVisible();
  expect(await code.textContent()).toBe(sample);
  await expect(code.locator('em')).toHaveCount(0);
  await expect(paragraphs).toHaveText(['Before', 'suffix', 'Second paragraph']);
  const raw = await code.evaluate((el) => el.innerHTML);
  expect(raw).toContain('&lt;em&gt;');

  await code.click();
  await toolbarButton.click();
  await expect(text).toHaveValue(sample);
  await expect(language).toHaveValue('java');
  const updated = 'int value = 42;\n\treturn value;';
  await text.fill(updated);
  await dialog.locator('[data-testid$="-code-submit"]').click();
  await expect(code).toHaveCount(1);
  await expect.poll(() => code.textContent()).toBe(updated);

  await code.evaluate((el) => {
    document.getElementById('editor')!.focus();
    const range = document.createRange();
    range.setStart(el.firstChild!, 0);
    range.collapse(true);
    const selection = document.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  await page.keyboard.press('Tab');
  await expect.poll(() => code.textContent()).toBe('    ' + updated);
  await page.keyboard.press('Shift+Tab');
  await expect.poll(() => code.textContent()).toBe(updated);
  await expect(editor).toBeFocused();

  const saved = page.waitForResponse((response) => response.request().method() === 'PATCH' &&
    new URL(response.url()).pathname === `/api/v1/notes/${noteId}`);
  await page.getByTestId('note-submit').click();
  expect((await saved).status()).toBe(200);
  await page.reload();
  await expect(code).toBeVisible();
  await expect.poll(() => code.textContent()).toBe(updated);
  await page.goto(`/roam?deck=${deckId}`);
  const face = page.frameLocator('iframe[data-side="question"]:visible');
  await expect(face.locator('pre code.language-java.hljs .hljs-number')).toHaveText('42');
});
