import { test, expect, type Frame, type Page } from '@playwright/test';
import { api, signIn } from './session';

/**
 * Field media in the rich-text editor, in a real browser.
 *
 * A field stores media by deck-scoped name, and the editing frame is a sandboxed, opaque-origin document without the
 * session cookie. Only a real browser applies the frame's base element to an image and withholds the cookie from the
 * frame's requests, so this suite checks that a stored image and a freshly uploaded one both load inside the frame.
 */

const baseURL = process.env.ENGRAM_E2E_BASE_URL;
if (!baseURL) {
  throw new Error(
    'ENGRAM_E2E_BASE_URL is not set. Run the suite with `npm run test:e2e`, which starts the Go server in the Playwright global setup and passes its address to the workers.',
  );
}

test.use({ baseURL });

// A 1x1 PNG: a real image, so a loaded <img> reports a natural width of 1.
const PNG_BASE64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

/** Creates a deck with the basic note type and returns their ids. */
async function seedDeck(page: Page, name: string): Promise<{ deckId: string; typeId: string }> {
  const deck = await api(page, 'POST', '/api/v1/decks', { name });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const type = await api(page, 'POST', `/api/v1/decks/${deckId}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  return { deckId, typeId: (type.json as { id: string }).id };
}

/** The editing frame of the first rich-text field, once it is shown. */
async function firstEditFrame(page: Page): Promise<Frame> {
  await expect(page.locator('iframe[src^="/edit-frame/"]').first()).toBeVisible();
  const frame = await (await page.getByTestId('note-field-front').elementHandle())?.contentFrame();
  expect(frame).toBeTruthy();
  return frame!;
}

/** Waits until the frame shows an image whose src attribute is name, and returns how it loaded. */
async function loadedImage(frame: Frame, name: string): Promise<{ path: string; width: number }> {
  const image = frame.locator(`#editor img[src="${name}"]`);
  await expect(image).toHaveCount(1);
  await expect.poll(() => image.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth > 0)).toBe(true);
  return image.evaluate((img: HTMLImageElement) => ({ path: new URL(img.src).pathname, width: img.naturalWidth }));
}

test('a stored image in a field loads inside the editing frame', async ({ page }) => {
  await signIn(page);
  const { deckId, typeId } = await seedDeck(page, 'Stored field image');
  const upload = await page.evaluate(
    async ({ deckId, png }) => {
      const session = await (await fetch('/api/v1/auth/session')).json();
      const bytes = Uint8Array.from(atob(png), (char) => char.charCodeAt(0));
      const form = new FormData();
      form.append('file', new File([bytes], 'map.png', { type: 'image/png' }));
      const res = await fetch(`/decks/${encodeURIComponent(deckId)}/media`, {
        method: 'POST',
        body: form,
        headers: { 'X-CSRF-Token': session.csrf_token ?? '' },
      });
      return { status: res.status, json: await res.json() };
    },
    { deckId, png: PNG_BASE64 },
  );
  expect(upload.status).toBe(201);
  const name = (upload.json as { name: string }).name;
  const created = await api(page, 'POST', `/api/v1/decks/${deckId}/notes`, {
    notes: [{ note_type: typeId, fields: { front: `<img src="${name}">`, back: 'back' } }],
  });
  expect(created.status).toBe(200);
  const list = await api(page, 'GET', `/api/v1/decks/${deckId}/notes`);
  const noteId = (list.json as { notes: Array<{ id: string }> }).notes[0]!.id;

  await page.goto(`/decks/${deckId}/notes/${noteId}/edit`);
  const loaded = await loadedImage(await firstEditFrame(page), name);
  expect(loaded.path).toMatch(new RegExp(`^/fm/[^/]+/${name}$`));
  expect(loaded.width).toBe(1);
});

test('an image uploaded from the toolbar loads inside the editing frame before the note is saved', async ({ page }) => {
  await signIn(page);
  const { deckId } = await seedDeck(page, 'Uploaded field image');
  await page.goto(`/decks/${deckId}/notes/new`);
  const frame = await firstEditFrame(page);

  const uploaded = page.waitForResponse((res) => res.url().endsWith(`/decks/${deckId}/media`) && res.request().method() === 'POST');
  await page
    .locator('[data-testid$="-file-input"]')
    .first()
    .setInputFiles({ name: 'map.png', mimeType: 'image/png', buffer: Buffer.from(PNG_BASE64, 'base64') });
  const name = ((await (await uploaded).json()) as { name: string }).name;
  expect(name).toMatch(/^[0-9a-f]{64}\.png$/);

  const loaded = await loadedImage(frame, name);
  expect(loaded.path).toMatch(new RegExp(`^/fm/[^/]+/${name}$`));
  expect(loaded.width).toBe(1);
});

test('pasting an image selects four resize handles and saves its new width on the card', async ({ page, context }) => {
  await signIn(page);
  const { deckId } = await seedDeck(page, 'Rich text image resize');
  await page.setViewportSize({ width: 1500, height: 1000 });
  await page.goto(`/decks/${deckId}/notes/new`);
  // The keyboard resize overlay belongs to the classic editor.
  await page.getByTestId('note-editor-mode-rich').click();
  const frame = await firstEditFrame(page);
  const editor = frame.locator('#editor');
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.evaluate(async () => {
    const canvas = document.createElement('canvas');
    canvas.width = 960;
    canvas.height = 480;
    const png = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'));
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': png! })]);
  });
  await editor.press('ControlOrMeta+V');

  const image = editor.locator('img');
  const overlay = frame.locator('.edit-image-resize');
  const handles = overlay.locator('button');
  await expect.poll(() => image.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBe(960);
  await expect(overlay).toBeVisible();
  await expect(handles).toHaveCount(4);
  await expect(overlay).toHaveCSS('border-top-color', 'rgb(37, 99, 235)');
  const originalWidth = await image.evaluate((el) => el.getBoundingClientRect().width);
  expect(originalWidth).toBeLessThanOrEqual(480);

  const handle = overlay.locator('[data-image-resize-corner="se"]');
  await handle.scrollIntoViewIfNeeded();
  const box = (await handle.boundingBox())!;
  const x = box.x + box.width / 2;
  const y = box.y + box.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x - 140, y, { steps: 8 });
  await page.mouse.up();
  const width = Math.round(originalWidth - 140);
  await expect(image).toHaveCSS('width', `${width}px`);
  await expect(image).toHaveCSS('height', `${width / 2}px`);
  await expect(editor.locator('[data-image-resize-corner]')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(overlay).toBeHidden();
  await image.click();
  await expect(overlay).toBeVisible();
  await handle.focus();
  await page.keyboard.press('ArrowRight');
  await expect(image).toHaveCSS('width', `${width + 8}px`);

  await page.frameLocator('iframe[src^="/edit-frame/"]').nth(1).locator('#editor').fill('Answer');
  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL(new RegExp(`/decks/${deckId}$`));
  const list = await api(page, 'GET', `/api/v1/decks/${deckId}/notes`);
  const noteId = (list.json as { notes: Array<{ id: string }> }).notes[0]!.id;
  await page.goto(`/decks/${deckId}/notes/${noteId}/edit`);
  const reopened = await firstEditFrame(page);
  await expect(reopened.locator('#editor img')).toHaveCSS('width', `${width + 8}px`);
  await expect(reopened.locator('.edit-image-resize')).toBeHidden();
  await page.goto(`/roam?deck=${deckId}`);
  const cardImage = page.frameLocator('iframe[data-side="question"]:visible').locator('img');
  await expect(cardImage).toHaveCSS('width', `${width + 8}px`);
  await expect(cardImage).toHaveCSS('height', `${(width + 8) / 2}px`);
});

test('pastes an image file through the sandbox without changing its bytes', async ({ page }) => {
  await signIn(page);
  const { deckId } = await seedDeck(page, 'Clipboard file image');
  await page.goto(`/decks/${deckId}/notes/new`);
  const frame = await firstEditFrame(page);
  const editor = frame.locator('#editor .ProseMirror');
  await editor.focus();

  const uploaded = page.waitForResponse((res) =>
    res.url().endsWith(`/decks/${deckId}/media`) && res.request().method() === 'POST');
  await editor.evaluate((element, png) => {
    const transfer = new DataTransfer();
    const bytes = Uint8Array.from(atob(png), (c) => c.charCodeAt(0));
    transfer.items.add(new File([bytes], '测试图片.png', { type: 'image/png' }));
    element.dispatchEvent(new ClipboardEvent('paste', { clipboardData: transfer, bubbles: true, cancelable: true }));
  }, PNG_BASE64);
  const response = await uploaded;
  expect(response.status()).toBe(201);
  const media = await response.json() as { name: string; url: string; mime: string };
  expect(media.mime).toBe('image/png');
  await loadedImage(frame, media.name);
  const stored = await page.request.get(media.url);
  expect(stored.ok()).toBe(true);
  expect(await stored.body()).toEqual(Buffer.from(PNG_BASE64, 'base64'));
});
