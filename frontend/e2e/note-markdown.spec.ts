import { test, expect, type Page } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

async function basicDeck(page: Page, name: string): Promise<{ deckId: string; noteType: string }> {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name });
  expect(deck.status).toBe(201);
  const { id: deckId } = deck.json as { id: string };
  const type = await api(page, 'POST', `/api/v1/decks/${deckId}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  return { deckId, noteType: (type.json as { id: string }).id };
}

async function onlyNote(page: Page, deckId: string): Promise<string> {
  const list = await api(page, 'GET', `/api/v1/decks/${deckId}/notes`);
  expect(list.status).toBe(200);
  const { notes } = list.json as { notes: Array<{ id: string }> };
  expect(notes).toHaveLength(1);
  return notes[0]!.id;
}

test('Markdown typed and pasted in the editor renders in the card frame and reopens as exact source', async ({ page, context }) => {
  const { deckId } = await basicDeck(page, 'Markdown editor');
  await page.goto(`/decks/${deckId}/notes/new`);
  await expect(page.getByTestId('note-editor-mode-markdown')).toBeVisible();
  await page.getByTestId('note-editor-mode-markdown').click();
  await page.getByTestId('note-preview-live').click();

  const front = page.getByTestId('note-field-front-markdown');
  const back = page.getByTestId('note-field-back-markdown');
  const typed = '**Typed heading**';
  const pasted = '_Pasted answer_  \r\n\r\n- One\r\n- Two\r\n\r\n<img id="markdown-injection" src="x">\r\n\rEnding  \t\r\n';
  await front.pressSequentially(typed);
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.evaluate((text) => navigator.clipboard.writeText(text), pasted);
  // The OS can rewrite line endings before the app sees them. Compare saved source to the paste event's text.
  await back.evaluate((node) => {
    (node as HTMLTextAreaElement).addEventListener('paste', (event) => {
      (node as HTMLTextAreaElement).dataset.clipboardText = event.clipboardData?.getData('text/plain') ?? '';
    }, { once: true });
  });
  await back.press('ControlOrMeta+V');
  const normalize = (text: string) => text.replace(/\r\n?/g, '\n');
  await expect(back).toHaveValue(normalize(pasted));
  const observedClipboard = await back.getAttribute('data-clipboard-text');
  expect(normalize(observedClipboard ?? '')).toBe(normalize(pasted));
  const edited = observedClipboard!.replace('Pasted', 'Really Pasted');
  await back.evaluate((field) => (field as HTMLTextAreaElement).setSelectionRange(1, 1));
  await back.pressSequentially('Really ');

  const preview = page.getByTestId('note-preview-panel');
  await expect(preview.frameLocator('iframe[data-side="question"]').locator('strong')).toHaveText('Typed heading');
  await expect(preview.frameLocator('iframe[data-side="answer"]').locator('em')).toHaveText('Really Pasted answer');
  await expect(preview.frameLocator('iframe[data-side="answer"]').locator('li')).toHaveText(['One', 'Two']);
  await expect(page.locator('#markdown-injection')).toHaveCount(0);

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByTestId('note-preview-toggle').click();
  await expect(preview).toBeVisible();
  await expect(preview.frameLocator('iframe[data-side="question"]').locator('strong')).toHaveText('Typed heading');
  await page.keyboard.press('Escape');
  await expect(preview).toBeHidden();

  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));
  const noteId = await onlyNote(page, deckId);
  await page.goto(`/decks/${deckId}/notes/${noteId}/edit`);
  await expect(front).toHaveValue(typed);
  await expect(back).toHaveValue(normalize(edited));
  await expect(page.getByTestId('note-preview-live')).toBeChecked();
  await expect(preview.frameLocator('iframe[data-side="question"]').locator('strong')).toHaveText('Typed heading');
  const saved = await api(page, 'GET', `/api/v1/notes/${noteId}`);
  expect(saved.json).toMatchObject({ markdown_fields: { front: typed, back: edited } });
});

test('cancelled replacement preserves legacy HTML and switching modes preserves a mixed note', async ({ page }) => {
  const { deckId, noteType } = await basicDeck(page, 'Mixed note editor');
  const frontHTML = '<em>Legacy front</em>';
  const backHTML = '<strong>Legacy back</strong>';
  const created = await api(page, 'POST', `/api/v1/decks/${deckId}/notes`, {
    notes: [{ note_type: noteType, fields: { front: frontHTML, back: backHTML } }],
  });
  expect(created.status).toBe(200);
  expect(created.json).toMatchObject({ created: 1, errors: [] });
  const noteId = await onlyNote(page, deckId);
  const path = `/decks/${deckId}/notes/${noteId}/edit`;
  const endpoint = `/api/v1/notes/${noteId}`;
  await page.goto(path);

  async function save(): Promise<void> {
    const saved = page.waitForResponse((res) => res.request().method() === 'PATCH' && res.url().endsWith(endpoint));
    await page.getByTestId('note-submit').click();
    expect((await saved).status()).toBe(200);
  }

  const rich = page.getByTestId('note-editor-mode-rich');
  const markdown = page.getByTestId('note-editor-mode-markdown');
  const replace = page.getByTestId('note-field-front-replace-markdown');
  const front = page.getByTestId('note-field-front-markdown');

  await expect(markdown).toBeVisible();
  await markdown.click();
  await replace.click();
  await page.getByTestId('note-field-conversion-cancel').click();
  await expect(front).toHaveCount(0);
  await rich.click();
  await save();
  const legacy = (await api(page, 'GET', endpoint)).json as { fields: Record<string, string>; markdown_fields?: Record<string, string> };
  expect(legacy.markdown_fields).toBeUndefined();
  expect(Object.values(legacy.fields)).toEqual(expect.arrayContaining([frontHTML, backHTML]));

  await markdown.click();
  await replace.click();
  await page.getByTestId('note-field-conversion-confirm').click();
  await expect(front).toHaveValue('');
  await front.fill('**Markdown front**  \n');
  await save();
  await page.goto(path);
  await expect(front).toHaveValue('**Markdown front**  \n');
  await expect(page.frameLocator('iframe[data-testid="note-field-back"]').locator('strong')).toHaveText('Legacy back');

  // Saving another edit from rich mode must not drop the source, even though the Markdown editor is hidden.
  await rich.click();
  await expect(front).toHaveCount(0);
  await page.getByTestId('note-tags-editor').fill('mixed');
  await save();
  await page.goto(path);
  await expect(front).toHaveValue('**Markdown front**  \n');
  const mixed = (await api(page, 'GET', endpoint)).json as typeof legacy;
  expect(Object.values(mixed.fields)).toContain(backHTML);
  expect(mixed.markdown_fields).toEqual({ front: '**Markdown front**  \n' });

  await rich.click();
  await page.getByTestId('note-field-front-convert-html').click();
  await page.getByTestId('note-field-conversion-confirm').click();
  await expect(page.frameLocator('iframe[data-testid="note-field-front"]').locator('strong')).toHaveText('Markdown front');
  await save();
  const converted = (await api(page, 'GET', endpoint)).json as typeof legacy;
  expect(converted.markdown_fields).toBeUndefined();
  expect(converted.fields).toEqual(mixed.fields);
});

test('a pasted Markdown image loads in the card frame and still loads after saving', async ({ page, context }) => {
  const { deckId } = await basicDeck(page, 'Markdown clipboard image');
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  const front = page.getByTestId('note-field-front-markdown');
  const back = page.getByTestId('note-field-back-markdown');
  await front.fill('What did you paste?');
  await back.fill('Before  after');
  await back.evaluate((node) => (node as HTMLTextAreaElement).setSelectionRange(7, 7));

  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.evaluate(async () => {
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 2;
    const drawing = canvas.getContext('2d')!;
    drawing.fillRect(0, 0, 2, 2);
    const png = await new Promise<Blob>((resolve) => canvas.toBlob((blob) => resolve(blob!), 'image/png'));
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': png })]);
  });
  const uploaded = page.waitForResponse((res) =>
    res.url().endsWith(`/decks/${deckId}/media`) && res.request().method() === 'POST', { timeout: 6000 });
  await back.press('ControlOrMeta+V');
  const response = await uploaded;
  expect(response.status()).toBe(201);
  const { name } = await response.json() as { name: string };
  const source = `Before ![](${name}) after`;
  await expect(back).toHaveValue(source);
  await page.getByTestId('note-preview-toggle').click();
  const image = page.getByTestId('note-preview-panel').frameLocator('iframe[data-side="answer"]').locator('img');
  const loaded = () => image.evaluate((node: HTMLImageElement) => node.complete && node.naturalWidth === 2);
  await expect.poll(loaded).toBe(true);

  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));
  await page.goto(`/decks/${deckId}/notes/${await onlyNote(page, deckId)}/edit`);
  await expect(back).toHaveValue(source);
  await page.getByTestId('note-preview-toggle').click();
  await expect.poll(loaded).toBe(true);
});

test('Markdown fields grow and shrink with content', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Growing Markdown field');
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  const back = page.getByTestId('note-field-back-markdown');
  const shortHeight = (await back.boundingBox())!.height;
  await back.fill(Array.from({ length: 18 }, (_, index) => `Line ${index + 1}`).join('\n'));
  await expect.poll(async () => (await back.boundingBox())!.height).toBeGreaterThan(shortHeight + 100);
  await expect.poll(() => back.evaluate((node) => node.scrollHeight - node.clientHeight)).toBeLessThanOrEqual(1);
  await back.fill('Short');
  await expect.poll(async () => (await back.boundingBox())!.height).toBe(shortHeight);
});

test('card previews distinguish inline code and highlight fenced code without guessing the language', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Markdown code');
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  await page.getByTestId('note-field-front-markdown').fill([
    'Use `AtomicInteger` here.',
    '',
    '~~~java',
    'public class Example {',
    '    String html = "<img id=code-not-an-image>";',
    '}',
    '~~~',
    '~~~not-a-language',
    'val example = 42;',
    '~~~',
  ].join('\n'));

  await page.getByTestId('note-preview-toggle').click();
  const frame = page.getByTestId('note-preview-panel').frameLocator('iframe[data-side="question"]');
  await expect(frame.locator('pre > code.language-java .hljs-keyword').first()).toHaveText('public');
  await expect(frame.locator('pre > code.language-java')).toContainText('<img id=code-not-an-image>');
  await expect(frame.locator('#code-not-an-image')).toHaveCount(0);
  await expect(frame.locator('pre > code.language-not-a-language')).toHaveText('val example = 42;');
  await expect(frame.locator('pre > code.language-not-a-language span')).toHaveCount(0);
  const inline = frame.locator('p > code');
  await expect(inline).toHaveText('AtomicInteger');
  await expect(inline).toHaveCSS('display', 'inline');
  await expect(inline).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await expect(frame.locator('pre > code.language-java')).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const block = frame.locator('pre').first();
  await expect(block).toHaveCSS('text-align', 'left');
  await expect(block).toHaveCSS('overflow-x', 'auto');
});

test('only Markdown defaults to manual preview and refreshes only on demand', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Manual preview deck');
  const path = `/decks/${deckId}/notes/new`;
  await page.goto(path);
  const live = page.getByTestId('note-preview-live');
  const panel = page.getByTestId('note-preview-panel');
  const open = page.getByTestId('note-preview-toggle');

  await expect(page.getByTestId('note-editor-mode-markdown')).toBeVisible();
  await expect(live).toHaveCount(0);
  await expect(panel).toBeVisible();
  await page.getByTestId('note-editor-mode-markdown').click();
  await expect(live).not.toBeChecked();
  await expect(panel).toHaveCount(0);
  await expect(open).toBeVisible();
  const front = page.getByTestId('note-field-front-markdown');
  const back = page.getByTestId('note-field-back-markdown');
  await front.fill('**Manual front**');
  await back.fill('_First version_');
  await expect(panel).toHaveCount(0);
  await open.click();
  await expect(panel.frameLocator('iframe[data-side="question"]').locator('strong')).toHaveText('Manual front');
  const answer = panel.frameLocator('iframe[data-side="answer"]').locator('em');
  await expect(answer).toHaveText('First version');

  await back.fill('_Second version_');
  await expect(panel.getByTestId('note-preview-stale')).toBeVisible();
  await expect(answer).toHaveText('First version');
  await panel.getByTestId('note-preview-refresh').click();
  await expect(answer).toHaveText('Second version');
  await expect(panel.getByTestId('note-preview-stale')).toHaveCount(0);

  await panel.getByTestId('note-preview-close').click();
  await expect(panel).toHaveCount(0);
  await expect(back).toHaveValue('_Second version_');
  await page.reload();
  await expect(page.getByTestId('note-editor-mode-rich')).toBeVisible();
  await expect(live).toHaveCount(0);
  await expect(panel).toBeVisible();

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByTestId('note-editor-mode-markdown').click();
  await expect(live).not.toBeChecked();
  await expect(panel).toHaveCount(0);
  await front.fill('**Phone preview**');
  await open.click();
  await expect(panel.frameLocator('iframe[data-side="question"]').locator('strong')).toHaveText('Phone preview');
  await page.keyboard.press('Escape');
  await expect(panel).toHaveCount(0);
  await live.click();
  await expect(live).toBeChecked();
  await expect(panel).toHaveCount(1);
});

test('Markdown cloze alternatives can be set before creating the note', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Markdown cloze alternatives' });
  expect(deck.status).toBe(201);
  const { id: deckId } = deck.json as { id: string };
  const type = await api(page, 'POST', `/api/v1/decks/${deckId}/note-types`, { stock_id: 'engram:cloze' });
  expect(type.status).toBe(201);
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  const text = page.getByTestId('note-field-text-markdown');
  const source = 'Hello {{c1::world}}.\n\nBye {{c1::**bye**}}\n\n{{c1::123}}';
  const identify = page.getByTestId('cloze-identify-draft');
  await text.fill('A previous draft: {{c1::old}}');
  await identify.click();
  await expect(page.getByTestId('cloze-alt-canonical')).toHaveText(['old']);
  await text.fill(source);
  await expect(page.getByTestId('cloze-alt-canonical')).toHaveCount(0);
  await identify.click();
  await expect(page.getByTestId('cloze-alt-canonical')).toHaveText(['world', 'bye', '123']);
  await page.getByTestId('cloze-alt-input-1-1').fill('world');
  await page.getByTestId('cloze-alt-add-btn-1-1').click();
  await expect(page.getByTestId('note-preview-panel')).toBeHidden();
  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));

  const noteId = await onlyNote(page, deckId);
  const note = await api(page, 'GET', `/api/v1/notes/${noteId}`);
  expect(note.json).toMatchObject({ markdown_fields: { text: source } });
  await page.goto(`/roam?deck=${deckId}`);
  const blanks = page.frameLocator('iframe[data-side="question"]:visible').locator('input.answer-input');
  await expect(blanks).toHaveCount(3);
  for (const [index, value] of ['world', 'world', '123'].entries()) {
    await blanks.nth(index).fill(value);
  }
  await blanks.last().press('Enter');
  await expect(page.getByTestId('roam-answer-feedback')).toContainText('100%');
});

test('Markdown tables scroll within the card and links remain readable on narrow screens', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Markdown table and links');
  await page.setViewportSize({ width: 390, height: 780 });
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  const target = 'https://example.com/docs/' + 'long-link-'.repeat(35);
  await page.getByTestId('note-field-front-markdown').fill([
    `[Open the docs](${target})`,
    '',
    target,
    '',
    '| First | Second | Third | Fourth | Fifth |',
    '| --- | ---: | --- | --- | --- |',
    '| A | 42 | C | D | E |',
    '| F | 18 | G | H | I |',
  ].join('\n'));
  await page.getByTestId('note-field-back-markdown').fill('Answer');
  await page.getByTestId('note-preview-toggle').click();
  const preview = page.getByTestId('note-preview-panel').frameLocator('iframe[data-side="question"]');
  const table = preview.getByRole('table');
  const link = preview.getByRole('link', { name: 'Open the docs' });
  await expect(table.getByRole('columnheader')).toHaveText(['First', 'Second', 'Third', 'Fourth', 'Fifth']);
  await expect(table.getByRole('columnheader').first()).toHaveCSS('border-top-width', '1px');
  await expect(table.getByRole('columnheader').nth(1)).toHaveCSS('text-align', 'right');
  await expect(link).toHaveCSS('text-decoration-line', 'underline');
  await expect(link).toHaveCSS('color', 'rgb(37, 99, 235)');
  await expect(preview.getByRole('link', { name: target })).toHaveCSS('overflow-wrap', 'anywhere');
  const scroller = preview.locator('[data-card-table-scroll]');
  await expect(scroller).toHaveCSS('overflow-x', 'auto');
  expect(await scroller.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeGreaterThan(0);
  expect(await table.evaluate((element) => element.ownerDocument.documentElement.scrollWidth))
    .toBe(await table.evaluate((element) => element.ownerDocument.documentElement.clientWidth));

  await page.evaluate(() => {
    window.open = (url, target, features) => {
      document.documentElement.dataset.openedCardLink = JSON.stringify([url, target, features]);
      return null;
    };
  });
  await link.click();
  await expect(page.locator('html')).toHaveAttribute(
    'data-opened-card-link', JSON.stringify([target, '_blank', 'noopener,noreferrer']),
  );

  await page.getByTestId('note-preview-close').click();
  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));
  await page.goto(`/roam?deck=${deckId}`);
  const roam = page.frameLocator('iframe[data-side="question"]:visible');
  const roamScroller = roam.locator('[data-card-table-scroll]');
  await expect(roam.getByRole('table')).toBeVisible();
  await page.evaluate(() => document.documentElement.classList.add('dark'));
  await expect(roam.getByRole('link', { name: 'Open the docs' })).toHaveCSS('color', 'rgb(96, 165, 250)');
  await roamScroller.press('ArrowRight');
  await expect.poll(() => roamScroller.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  await expect(roam.getByRole('table')).toBeVisible();
});

test('large Markdown images keep their ratio and accept a custom width', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Markdown image sizing');
  const imageName = await page.evaluate(async (id) => {
    const canvas = document.createElement('canvas');
    canvas.width = 1200;
    canvas.height = 600;
    const png = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'));
    const session = await (await fetch('/api/v1/auth/session')).json();
    const form = new FormData();
    form.append('file', new File([png!], 'wide.png', { type: 'image/png' }));
    const result = await fetch(`/decks/${id}/media`, { method: 'POST', body: form, headers: { 'X-CSRF-Token': session.csrf_token } });
    if (result.status !== 201) throw new Error(`Image upload returned ${result.status}`);
    return (await result.json()).name as string;
  }, deckId);
  await page.setViewportSize({ width: 1500, height: 1000 });
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  await page.getByTestId('note-field-front-markdown').fill([
    `![Default image](${imageName} "Image caption")`,
    '',
    `![Custom width](${imageName} "width=240")`,
  ].join('\n'));
  await page.getByTestId('note-field-back-markdown').fill('Answer');
  await page.getByTestId('note-preview-toggle').click();
  const preview = page.getByTestId('note-preview-panel').frameLocator('iframe[data-side="question"]');
  const defaultImage = preview.getByRole('img', { name: 'Default image' });
  await expect(defaultImage).toHaveAttribute('title', 'Image caption');
  await expect.poll(() => defaultImage.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBe(1200);
  const size = await defaultImage.boundingBox();
  expect(size!.width).toBeLessThanOrEqual(480);
  expect(size!.width / size!.height).toBeCloseTo(2, 1);
  const custom = preview.getByRole('img', { name: 'Custom width' });
  await expect(custom).toHaveCSS('width', '240px');
  await expect(custom).toHaveCSS('height', '120px');
  await expect(custom).not.toHaveAttribute('title', 'width=240');

  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));
  await page.goto(`/roam?deck=${deckId}`);
  const roam = page.frameLocator('iframe[data-side="question"]:visible').getByRole('img', { name: 'Custom width' });
  await expect(roam).toHaveCSS('width', '240px');
  await roam.click();
  await expect(page.getByTestId('roam-image-viewer')).toBeVisible();
});

test('Markdown Tab and Shift+Tab change selected lines without moving focus', async ({ page }) => {
  const { deckId } = await basicDeck(page, 'Markdown indentation');
  await page.goto(`/decks/${deckId}/notes/new`);
  await page.getByTestId('note-editor-mode-markdown').click();
  const editor = page.getByTestId('note-field-front-markdown');
  await editor.fill('one\ntwo');
  await editor.selectText();
  await editor.press('Tab');
  await expect(editor).toBeFocused();
  await expect(editor).toHaveValue('    one\n    two');
  await editor.press('Shift+Tab');
  await expect(editor).toBeFocused();
  await expect(editor).toHaveValue('one\ntwo');
});
