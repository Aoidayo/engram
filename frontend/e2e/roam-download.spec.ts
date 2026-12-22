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

  let mediaFetches = 0;
  page.on('request', (request) => {
    if (request.url().includes('/fm/') && request.resourceType() === 'fetch') mediaFetches++;
  });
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
  expect(mediaFetches).toBe(1);

  await download.click();
  await expect(download).toHaveAccessibleName(/Update download|更新下载/);
  expect(mediaFetches).toBe(1);
  await expect(question).toContainText('Card 121');

  await page.route(`**${path}/preview/media`, async (route) => {
    const res = await route.fetch();
    const manifest = await res.json() as { files: Array<{ name: string; version: string }> };
    for (const file of manifest.files) file.version = 'changed';
    await route.fulfill({ response: res, json: manifest });
  });
  await download.click();
  await expect(download).toHaveAccessibleName(/Update download|更新下载/);
  expect(mediaFetches).toBe(2);
});

test('updating a download keeps the prior snapshot until a new one is ready', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam updating deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  const note_type = (type.json as { id: string }).id;
  const seed = (front: string) => ({ note_type, fields: { front, back: 'Answer' } });
  expect((await api(page, 'POST', path + '/notes', { notes: ['First', 'Keep', 'Last'].map(seed) })).json)
    .toMatchObject({ created: 3 });
  const listing = await api(page, 'GET', path + '/notes');
  const notes = (listing.json as { notes: Array<{ id: string; fields: { front: string } }> }).notes;
  const first = notes.find((note) => note.fields.front === 'First')!;
  const keep = notes.find((note) => note.fields.front === 'Keep')!;

  await page.goto(`/roam?deck=${id}&order=created`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const button = page.getByTestId('roam-download');
  const status = page.getByTestId('roam-download-status');
  const freshness = page.getByTestId('roam-deck-freshness');
  await expect(question).toHaveText('First');
  await button.click();
  await expect(button).toHaveAccessibleName(/Update download|更新下载/);
  await expect(freshness).toHaveText(/Up to date|已是最新/);
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Keep');

  expect((await api(page, 'PATCH', `/api/v1/notes/${keep.id}`, seed('Keep updated'))).status).toBe(200);
  expect((await api(page, 'DELETE', `/api/v1/notes/${first.id}`)).status).toBe(200);
  expect((await api(page, 'POST', path + '/notes', { notes: ['Added', 'Added again'].map(seed) })).json)
    .toMatchObject({ created: 2 });
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(freshness).toHaveText(/Update available · Modified|有更新 · 修改：/);

  const fullBatch = (url: URL) => url.pathname === path + '/preview/cards' && url.searchParams.get('per_page') === '100';
  let release: (() => void) | undefined;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route(fullBatch, async (route) => {
    await gate;
    await route.abort().catch(() => {});
  });
  const started = page.waitForRequest((request) => fullBatch(new URL(request.url())));
  await button.click();
  await started;
  await expect(question).toHaveText('Keep');
  await button.click();
  release!();
  await page.unroute(fullBatch);
  await expect(button).toHaveAccessibleName(/Update download|更新下载/);
  await expect(question).toHaveText('Keep');

  await page.route(fullBatch, (route) => route.fulfill({ status: 503, json: {} }));
  await button.click();
  await expect(status).toContainText(/previous download is still available|仍可使用上次下载/);
  await expect(question).toHaveText('Keep');
  await page.unroute(fullBatch);

  await button.click();
  await expect(question).toHaveText('Keep updated');
  await expect(freshness).toHaveText(/Up to date|已是最新/);
  await expect(page.getByTestId('roam-prev')).toBeDisabled();
  await page.getByTestId('roam-questions').click();
  await expect(page.getByTestId('roam-question-summary')).toHaveText(['Keep updated', 'Last', 'Added', 'Added again']);
  await page.keyboard.press('Escape');
  expect((await api(page, 'DELETE', `/api/v1/notes/${keep.id}`)).status).toBe(200);
  await button.click();
  await expect(question).toHaveText('Last');
});

test('native clients hide the temporary roam download in both toolbar modes', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Native roam deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  expect((await api(page, 'POST', path + '/notes', {
    notes: [{ note_type: (type.json as { id: string }).id, fields: { front: 'Native card', back: 'Answer' } }],
  })).json).toMatchObject({ created: 1 });

  const address = `/roam?deck=${id}&order=created`;
  const download = page.getByTestId('roam-download');
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await page.goto(address);
  await expect(question).toHaveText('Native card');
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await expect(download).toBeVisible();
  await page.getByTestId('roam-focus-exit').click();
  await expect(download).toBeVisible();

  await page.addInitScript(() => { Object.defineProperty(window, '__ENGRAM_DESKTOP__', { value: true }); });
  await page.route('**/api/v1/client/sync', route => route.fulfill({ json: { status: 'disabled', decks: [] } }));
  await page.goto(address);
  await expect(question).toHaveText('Native card');
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await expect(download).toHaveCount(0);
  await expect(page.getByTestId('roam-questions')).toBeVisible();
  await page.getByTestId('roam-focus-exit').click();
  await expect(download).toHaveCount(0);
});
