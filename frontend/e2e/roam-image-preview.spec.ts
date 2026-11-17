import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('a roaming card image opens a zoomable, draggable preview without flipping the card', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Image preview deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  const uploaded = await page.evaluate(async (deckId) => {
    const session = await (await fetch('/api/v1/auth/session')).json();
    const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
    const form = new FormData();
    form.append('file', new File([Uint8Array.from(atob(png), (letter) => letter.charCodeAt(0))], 'picture.png', { type: 'image/png' }));
    const response = await fetch(`/decks/${deckId}/media`, { method: 'POST', body: form, headers: { 'X-CSRF-Token': session.csrf_token } });
    return { status: response.status, body: await response.json() };
  }, id);
  expect(uploaded.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: [{ note_type: (type.json as { id: string }).id, fields: {
      front: `Look at the picture <img src="${uploaded.body.name}" alt="Test picture" width="40" height="40">`,
      back: 'Do not reveal this answer',
    } }],
  });
  expect(notes.json).toMatchObject({ created: 1 });
  await page.goto(`/roam?deck=${id}&focus=1`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await question.getByRole('img', { name: 'Test picture' }).click();
  const dialog = page.getByTestId('roam-image-viewer');
  const image = dialog.getByRole('img', { name: 'Test picture' });
  await expect(dialog).toBeVisible({ timeout: 4000 });
  await expect.poll(() => image.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth > 0)).toBe(true);
  await expect(image).toHaveAttribute('src', /\/fm\//);
  await dialog.getByTestId('roam-image-zoom-in').click();
  await expect(dialog.getByTestId('roam-image-zoom-level')).toHaveText('125%');

  const stage = await dialog.getByTestId('roam-image-stage').boundingBox();
  expect(stage).not.toBeNull();
  const before = await image.boundingBox();
  await page.mouse.move(stage!.x + stage!.width / 2, stage!.y + stage!.height / 2);
  await page.mouse.down();
  await page.mouse.move(stage!.x + stage!.width / 2 + 42, stage!.y + stage!.height / 2 + 24, { steps: 3 });
  await page.mouse.up();
  const after = await image.boundingBox();
  expect(after!.x - before!.x).toBeCloseTo(42, 0);
  expect(after!.y - before!.y).toBeCloseTo(24, 0);

  await dialog.getByTestId('roam-image-zoom-out').click();
  await expect(dialog.getByTestId('roam-image-zoom-level')).toHaveText('100%');
  await page.mouse.move(stage!.x + stage!.width / 2, stage!.y + stage!.height / 2);
  await page.mouse.wheel(0, -120);
  await expect(dialog.getByTestId('roam-image-zoom-level')).toHaveText('125%');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(question).toContainText('Look at the picture');
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await question.getByRole('img', { name: 'Test picture' }).press('Enter');
  await expect(dialog).toBeVisible();
  await expect(dialog.getByTestId('roam-image-zoom-level')).toHaveText('100%');
});
