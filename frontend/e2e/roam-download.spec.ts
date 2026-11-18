import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('roam downloads card batches and local media without replacing the current card', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam download deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const uploaded = await page.evaluate(async (deckId) => {
    const session = await (await fetch('/api/v1/auth/session')).json();
    const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
    const data = Uint8Array.from(atob(png), (letter) => letter.charCodeAt(0));
    const form = new FormData();
    form.append('file', new File([data], 'picture.png', { type: 'image/png' }));
    const res = await fetch(`/decks/${deckId}/media`, { method: 'POST', body: form, headers: { 'X-CSRF-Token': session.csrf_token } });
    return { status: res.status, name: (await res.json()).name as string };
  }, id);
  expect(uploaded.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const created = await api(page, 'POST', path + '/notes', {
    notes: Array.from({ length: 121 }, (_, i) => ({
      note_type: noteType,
      fields: {
        front: `Card ${i + 1}${i === 120 ? ` <img src="${uploaded.name}" alt="Downloaded picture">` : ''}`,
        back: 'Answer',
      },
    })),
  });
  expect(created.json).toMatchObject({ created: 121 });

  const cardRequests: number[] = [];
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (url.pathname === path + '/preview/cards') cardRequests.push(Number(url.searchParams.get('per_page')));
  });
  await page.goto(`/roam?deck=${id}&order=created`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(question).toHaveText('Card 1');

  const mediaPreload = page.waitForResponse((response) =>
    response.url().includes('/fm/') && response.url().endsWith(encodeURIComponent(uploaded.name)) &&
    response.request().resourceType() === 'fetch' && response.ok());
  const download = page.getByTestId('roam-download');
  await download.click();
  await expect(page.getByTestId('roam-download-status')).toHaveText(/Cards loaded and local media prefetched|卡片已载入，已预取本地媒体/);
  const mediaURL = (await mediaPreload).url();
  await expect(question).toHaveText('Card 1');
  expect(cardRequests.filter((size) => size === 100)).toHaveLength(2);
  const prior = cardRequests.length;

  await page.getByTestId('roam-questions').click();
  await page.getByTestId('roam-question-number').fill('121');
  await page.getByTestId('roam-question-jump').click();
  await expect(question).toContainText('Card 121');
  const image = question.getByRole('img', { name: 'Downloaded picture' });
  await expect.poll(() => image.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBeGreaterThan(0);
  expect(await image.evaluate((el: HTMLImageElement) => el.currentSrc)).toBe(mediaURL);
  expect(cardRequests).toHaveLength(prior);
});
