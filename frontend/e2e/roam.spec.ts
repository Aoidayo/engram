import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('the independent roam entry flips and browses one deck without review writes', async ({ page }) => {
  page.setDefaultTimeout(7000);
  await page.setViewportSize({ width: 1920, height: 900 });
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam deck' });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const apiDeck = `/api/v1/decks/${deckId}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const seed = ['First', 'Second', 'Third'];
  const created = await api(page, 'POST', apiDeck + '/notes', {
    notes: seed.map((front) => ({ note_type: noteType, fields: { front, back: `${front} answer` } })),
  });
  expect(created.json).toMatchObject({ created: 3 });
  const list = await api(page, 'GET', apiDeck + '/notes');
  const ids = Object.fromEntries((list.json as { notes: { id: string; fields: { front: string } }[] }).notes
    .map(({ id, fields }) => [fields.front, id]));
  const moved = await api(page, 'POST', apiDeck + '/notes/reorder', {
    note_id: ids['Second'], target_id: ids['First'], placement: 'before',
  });
  expect(moved.status).toBe(204);

  await page.goto('/');

  await page.evaluate(() => localStorage.setItem('engram-roam-directory-mode', 'detailed'));
  const writes: string[] = [];
  const queueReads: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (!['GET', 'HEAD'].includes(request.method()) && path.startsWith('/api/')) writes.push(path);
    if (new URL(page.url()).pathname === '/roam' && path === '/api/v1/decks/queue-counts') queueReads.push(path);
  });
  const sidebar = page.getByTestId('app-sidebar');
  const roam = sidebar.getByTestId('sidebar-roam').locator('a[href="/roam"]');
  await expect(sidebar.locator('a[href="/review"]')).toBeVisible();
  await roam.click();
  await expect(page).toHaveURL(/\/roam$/);
  await expect(page.getByTestId('roam-pick-deck')).toBeVisible();
  await expect(page.getByTestId('roam-order')).toHaveText(/Directory order|目录顺序/);
  await page.getByTestId('roam-deck').click();
  await page.getByRole('option', { name: 'Roam deck', exact: true }).click();
  await expect(page).toHaveURL(url => url.pathname === '/roam' && url.searchParams.get('deck') === deckId && url.searchParams.get('order') === 'directory');
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  // Selecting a deck writes the address without replacing the route store. The whole reading
  // canvas must still use the same backdrop as the header and controls, with no white side rail.
  const stage = page.locator('main').first();
  await expect(stage).toHaveCSS('background-color', 'rgb(240, 239, 237)');
  const stageBox = (await stage.boundingBox())!;
  expect(stageBox.x).toBeLessThanOrEqual(0.5);
  expect(stageBox.x + stageBox.width).toBeGreaterThanOrEqual((page.viewportSize()?.width ?? 0) - 0.5);
  await expect(sidebar).toHaveCount(0);

  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const answer = page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa');
  const frame = page.locator('iframe[data-card-frame]:visible');
  const previous = page.getByTestId('roam-prev');
  const next = page.getByTestId('roam-next');
  await expect(page.getByTestId('roam-controls').getByRole('button')).toHaveCount(3);
  await expect(previous).toBeDisabled();
  await expect(question).toHaveText('Second');
  const outgoing = await frame.elementHandle();
  const outgoingFrame = await outgoing!.contentFrame();
  await outgoingFrame!.evaluate(() => { document.documentElement.dataset.roamFrameProbe = 'retained'; });
  const warm = page.getByTestId('roam-warm-frame').locator('iframe');
  await expect(warm.contentFrame().locator('#qa')).toHaveText('First', { timeout: 3500 });
  const warmedFrame = await warm.elementHandle();
  await page.getByTestId('roam-flip').click();
  await expect(frame).toHaveCount(1);
  await expect(answer).toContainText('Second answer');
  await next.click();
  await expect(question).toHaveText('First');
  expect(await warmedFrame!.evaluate((element) => element.isConnected && getComputedStyle(element).visibility === 'visible')).toBe(true);
  await previous.click();
  await expect(question).toHaveText('Second');
  expect(await outgoing!.evaluate((element) => element.isConnected && getComputedStyle(element).visibility === 'visible')).toBe(true);
  expect(await outgoing!.contentFrame()).toBe(outgoingFrame);
  expect(await outgoingFrame!.evaluate(() => document.documentElement.dataset.roamFrameProbe)).toBe('retained');
  await expect(page.getByTestId('roam-card-loading')).toBeHidden();

  await page.getByTestId('roam-focus-exit').click();
  await expect(sidebar).toBeVisible();
  await expect(page).toHaveURL(url => url.searchParams.get('focus') === '0');
  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /^(Sequential|顺序)$/ }).click();
  await expect(page).toHaveURL((url) => url.searchParams.get('order') === 'created');
  await expect(question).toHaveText('First');
  await page.reload();
  await expect(question).toHaveText('First');
  await expect(sidebar).toBeVisible();

  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /Custom order|自定义顺序/ }).click();
  await expect(question).toHaveText('Second');
  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /Custom order|自定义顺序/ }).click();
  await expect(question).toHaveText('Second');
  await next.click();
  await expect(question).toHaveText('First');
  await page.reload();
  await expect(question).toHaveText('First');

  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /Random|随机/ }).click();
  const seen: string[] = [];
  for (let index = 0; index < 3; index++) {
    if (index < 2) await expect(next).toBeEnabled();
    await expect(question).toHaveText(/^(First|Second|Third)$/);
    if (index > 0) await expect(question).not.toHaveText(seen[index - 1]!);
    seen.push(await question.innerText());
    if (index < 2) await next.click();
  }
  expect(seen.toSorted()).toEqual(seed.toSorted());
  await expect(next).toBeDisabled();
  await previous.click();
  await expect(question).toHaveText(seen[1]!);
  await page.getByTestId('roam-questions').click();
  const questions = page.getByTestId('roam-questions-drawer');
  await expect(questions.getByTestId('roam-question-summary')).toHaveText(seen);
  await questions.getByTestId('roam-question-1').click();
  await expect(question).toHaveText(seen[0]!);
  await questions.getByTestId('roam-question-number').fill('3');
  await questions.getByTestId('roam-question-jump').click();
  await expect(question).toHaveText(seen[2]!);
  await expect(page).toHaveURL((url) => url.searchParams.get('order') === 'random' && url.searchParams.get('at') === '3');
  await page.goto(`/decks/${deckId}?sort=custom`);
  await page.getByTestId('deck-roam-open').click();
  await expect(page).toHaveURL(url => url.pathname === '/roam' && url.searchParams.get('deck') === deckId && url.searchParams.get('order') === 'custom');
  await expect(question).toHaveText('Second');
  await page.goto(`/decks/${deckId}?sort=created`);
  await page.getByTestId('deck-roam-open').click();
  await expect(page).toHaveURL((url) => url.pathname === '/roam' && url.searchParams.get('order') === 'created');
  await expect(question).toHaveText('First');
  expect(writes).toEqual([]);
  expect(queueReads).toEqual([]);
});

test('the default Today belongs to roaming and Study Today still runs its own workflow', async ({ page }) => {
  page.setDefaultTimeout(7000);
  await signIn(page);
  const fixture = await api(page, 'POST', '/api/v1/decks', { name: 'Today browse deck' });
  expect(fixture.status).toBe(201);
  const { id } = fixture.json as { id: string };
  const type = await api(page, 'POST', `/api/v1/decks/${id}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const apiDeck = `/api/v1/decks/${id}`;
  const labels = ['Today First', 'Today Second', 'Today Third'];
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: labels.map((front) => ({
      note_type: (type.json as { id: string }).id, fields: { front, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 3 });
  const list = await api(page, 'GET', apiDeck + '/notes');
  const noteIds = Object.fromEntries((list.json as { notes: { id: string; fields: { front: string } }[] }).notes
    .map(({ id: noteId, fields }) => [fields.front, noteId]));
  const moved = await api(page, 'POST', apiDeck + '/notes/reorder', {
    note_id: noteIds['Today Second'], target_id: noteIds['Today First'], placement: 'before',
  });
  expect(moved.status).toBe(204);

  const schedulerReads: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (['/api/v1/stats/summary', '/api/v1/decks/queue-counts'].includes(path)) schedulerReads.push(path);
  });

  await page.goto('/');
  const today = page.getByTestId('roam-today');
  await expect(today).toBeVisible();
  const sidebar = page.getByTestId('app-sidebar');
  const roamGroup = sidebar.getByTestId('sidebar-roam');
  const studyGroup = sidebar.getByTestId('sidebar-study');
  await expect(roamGroup.locator('a[href="/"]')).toHaveAttribute('aria-current', 'page');
  await expect(roamGroup.locator('a[href="/roam"]')).toBeVisible();
  await expect(studyGroup.locator('a[href="/study/today"]')).not.toHaveAttribute('aria-current', 'page');
  await expect(studyGroup.locator('a[href="/review"]')).toBeVisible();
  await expect(page.getByTestId('home-summary')).toHaveCount(0);
  await expect(page.getByTestId(`roam-today-card-count-${id}`)).toHaveText('3');
  await page.getByTestId('roam-today-start').click();
  await expect(page.getByTestId('roam-pick-deck')).toBeVisible();
  await roamGroup.locator('a[href="/"]').click();
  await expect(today).toBeVisible();
  await page.getByTestId(`roam-today-deck-${id}`).click();
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await page.getByTestId('roam-focus-exit').click();
  const order = page.getByTestId('roam-order');
  await expect(order).toHaveText(/Directory order|目录顺序/);
  await expect(question).toHaveText('Today Second');
  await order.click();
  await page.getByRole('option', { name: /^(Sequential|顺序)$/ }).click();
  await expect(question).toHaveText('Today First');
  await order.click();
  await page.getByRole('option', { name: /^(Random|随机)$/ }).click();
  await expect(order).toHaveText(/Random|随机/);
  await expect(question).toHaveText(/^Today (First|Second|Third)$/);
  expect(schedulerReads).toEqual([]);

  await studyGroup.locator('a[href="/study/today"]').click();
  await expect(page).toHaveURL(/\/study\/today$/);
  await expect(page.getByTestId('home-summary')).toBeVisible();
  await expect(studyGroup.locator('a[href="/study/today"]')).toHaveAttribute('aria-current', 'page');
  await page.getByTestId('home-start-review').click();
  await expect(page).toHaveURL(/\/review$/);
  await page.getByTestId('review-exit').click();
  await expect(page).toHaveURL(/\/study\/today$/);
  await expect(page.getByTestId('home-summary')).toBeVisible();
});

test('roaming shortcuts work in the page and card frame and edit the current note', async ({ page }) => {
  page.setDefaultTimeout(7000);
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam keyboard deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const apiDeck = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: [
      { note_type: noteType, fields: { front: 'Shortcut upper', back: 'Upper answer <input aria-label="Card input">' } },
      { note_type: noteType, fields: { front: 'Shortcut lower', back: 'Lower answer' } },
    ],
  });
  expect(notes.json).toMatchObject({ created: 2 });
  const list = await api(page, 'GET', apiDeck + '/notes');
  const ids = Object.fromEntries((list.json as { notes: { id: string; fields: { front: string } }[] }).notes
    .map((note) => [note.fields.front, note.id]));
  expect(ids['Shortcut lower']).toBeDefined();
  expect(ids['Shortcut upper']).toBeDefined();

  const browsePath = `/roam?deck=${id}&order=custom&focus=0`;
  await page.goto(browsePath);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const answer = page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa');
  await expect(question).toHaveText('Shortcut upper');

  await page.keyboard.press('Space');
  await expect(answer).toContainText('Upper answer');
  const input = answer.getByRole('textbox', { name: 'Card input' });
  await input.pressSequentially('e ');
  await input.press('ArrowLeft');
  await expect(input).toHaveValue('e ');
  await expect(answer).toContainText('Upper answer');

  await answer.click({ position: { x: 6, y: 6 } });
  await page.keyboard.press('Space');
  await expect(question).toHaveText('Shortcut upper');
  await question.click();
  await page.keyboard.press('ArrowRight');
  await expect(question).toHaveText('Shortcut lower');
  await page.keyboard.press('ArrowLeft');
  await expect(question).toHaveText('Shortcut upper');

  await page.getByTestId('roam-order').focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('listbox')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(question).toHaveText('Shortcut upper');

  await question.click();
  await page.keyboard.press('ArrowRight');
  await expect(question).toHaveText('Shortcut lower');
  await question.click();
  await page.keyboard.press('e');
  await expect(page.getByTestId('note-editor-form')).toBeVisible();
  expect(new URL(page.url()).pathname).toBe(`/decks/${id}/notes/${ids['Shortcut lower']}`);
  const reorder = await api(page, 'POST', apiDeck + '/notes/reorder', {
    note_id: ids['Shortcut lower'], target_id: ids['Shortcut upper'], placement: 'before',
  });
  expect(reorder.status).toBe(204);
  // The first rank can already be stale when another edit or reorder lands.
  await page.route('**/preview/card-position?**', (route) => route.fulfill({ json: { position: 2 } }), { times: 1 });
  await page.getByTestId('note-edit-back').click();
  await expect(page).toHaveURL((url) => url.pathname === '/roam' && url.searchParams.get('deck') === id);
  await expect(page.getByTestId('roam-order')).toHaveText(/Custom order|自定义顺序/);
  await expect(question).toHaveText('Shortcut lower');
});

test('the edit button returns to the same card and reuses the full random sequence', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Random resume deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const apiDeck = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: Array.from({ length: 5 }, (_, index) => ({
      note_type: noteType, fields: { front: `Resume card ${index + 1}`, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 5 });

  await page.goto(`/roam?deck=${id}&order=random`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const previous = page.getByTestId('roam-prev');
  const next = page.getByTestId('roam-next');
  const seen: string[] = [];
  for (let index = 0; index < 5; index++) {
    await expect(question).toHaveText(/^Resume card [1-5]$/);
    if (index > 0) await expect(question).not.toHaveText(seen[index - 1]!);
    seen.push(await question.innerText());
    if (index < 4) await next.click();
  }
  expect(new Set(seen).size).toBe(5);
  await previous.click();
  await expect(question).toHaveText(seen[3]!);
  await previous.click();
  await expect(question).toHaveText(seen[2]!);

  const sidebar = page.getByTestId('app-sidebar');
  const focusHeader = page.getByTestId('roam-focus-header');
  const focusProgress = page.getByTestId('roam-focus-progress');
  await expect(sidebar).toHaveCount(0);
  await expect(focusHeader).toBeVisible();
  await page.getByTestId('roam-focus-exit').click();
  await expect(sidebar).toBeVisible();
  await page.getByTestId('roam-flip').click();
  const answer = page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa');
  await expect(answer).toContainText(seen[2]!);
  await page.getByTestId('roam-focus-enter').click();
  await expect(sidebar).toHaveCount(0);
  await expect(focusHeader).toContainText('Random resume deck');
  await expect(focusProgress).toHaveText('3 / 5');
  await expect(answer).toContainText(seen[2]!);
  await expect(page.getByTestId('roam-deck')).toHaveCount(0);
  await page.getByTestId('roam-flip').click();
  await expect(question).toHaveText(seen[2]!);
  await next.click();
  await expect(question).toHaveText(seen[3]!);
  await expect(focusProgress).toHaveText('4 / 5');
  await previous.click();
  await expect(question).toHaveText(seen[2]!);

  await page.getByTestId('roam-edit').click();
  await expect(page.getByTestId('note-editor-form')).toBeVisible();
  await page.reload();
  const saved = page.waitForResponse((response) => response.ok() && ['PATCH', 'PUT'].includes(response.request().method())
    && new URL(response.url()).pathname.startsWith('/api/v1/notes/'));
  await page.getByTestId('note-submit').click();
  await saved;
  const appended = await api(page, 'POST', apiDeck + '/notes', {
    notes: [{ note_type: noteType, fields: { front: 'New resume card', back: 'Answer' } }],
  });
  expect(appended.json).toMatchObject({ created: 1 });
  await page.getByTestId('note-edit-back').click();
  await expect(question).toHaveText(seen[2]!);
  await expect(focusProgress).toHaveText('3 / 6');
  await expect(sidebar).toHaveCount(0);

  await question.click();
  await page.keyboard.press('Escape');
  await expect(sidebar).toBeVisible();
  await expect(focusHeader).toHaveCount(0);
  await expect(question).toHaveText(seen[2]!);
  await previous.click();
  await expect(question).toHaveText(seen[1]!);
  await previous.click();
  await expect(question).toHaveText(seen[0]!);
  for (const label of [...seen.slice(1), 'New resume card']) {
    await next.click();
    await expect(question).toHaveText(label);
  }
});

test('flipping a roaming card scrolls inside its stable viewport, while study still scrolls the page', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 650 });
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam scrolling deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const apiDeck = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: [{ note_type: noteType, fields: {
      front: '<div style="height:1100px">Long question</div>',
      back: '<div style="height:800px">Answer content</div>',
    } }],
  });
  expect(notes.json).toMatchObject({ created: 1 });

  await page.goto(`/roam?deck=${id}`);
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toContainText('Long question');
  await expect(page.getByTestId('roam-scroll-toggle')).toHaveCount(0);
  await page.keyboard.press('Space');
  const iframe = page.locator('iframe[data-side="answer"]:visible');
  await expect(page.frameLocator('iframe[data-side="answer"]:visible').locator('#answer')).toBeAttached();
  await expect.poll(async () => (await iframe.boundingBox())?.height ?? 0).toBeGreaterThan(120);
  await expect.poll(async () => (await iframe.boundingBox())?.height ?? 0).toBeLessThan(650);
  const scroll = await page.frameLocator('iframe[data-side="answer"]:visible').locator('html').evaluate((element) => {
    const view = element.ownerDocument.defaultView!;
    view.scrollTo(0, 500);
    return {
      clientHeight: element.clientHeight,
      scrollHeight: element.scrollHeight,
      scrollTop: Math.max(element.scrollTop, view.scrollY),
    };
  });
  expect(scroll.scrollHeight).toBeGreaterThan(scroll.clientHeight + 100);
  expect(scroll.scrollTop).toBeGreaterThan(100);
  expect(await page.evaluate(() => window.scrollY)).toBeLessThan(100);

  await page.goto(`/review?deck=${id}`);
  await expect(page.getByTestId('review-scroll-toggle')).toBeChecked();
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toContainText('Long question');
  await page.keyboard.press('Space');
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(650);
});

test('the roaming controls stay fixed and long card faces scroll inside the reading viewport', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Stable roam controls deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const apiDeck = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: [{ note_type: noteType, fields: {
      front: 'Short question',
      back: '<div style="height:1250px">Long answer</div>',
    } }],
  });
  expect(notes.json).toMatchObject({ created: 1 });

  const bar = page.getByTestId('roam-controls');
  const box = () => bar.evaluate((el) => {
    const { x, y, width, height } = el.getBoundingClientRect();
    return { x, y, width, height };
  });
  const frameHeight = (side: string) => page.locator(`iframe[data-side="${side}"]:visible`).evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  for (const size of [{ width: 1280, height: 650 }, { width: 390, height: 740 }]) {
    await page.setViewportSize(size);
    await page.goto(`/roam?deck=${id}`);
    await expect.poll(() => frameHeight('question')).toBeGreaterThan(0);
    await expect.poll(() => frameHeight('question')).toBeLessThan(size.height);
    const questionHeight = await frameHeight('question');
    const front = await box();
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeLessThan(2);

    await page.getByTestId('roam-flip').click();
    await expect.poll(() => frameHeight('answer')).toBeGreaterThan(100);
    await expect.poll(() => frameHeight('answer')).toBeLessThan(size.height);
    await expect.poll(box).toEqual(front);
    const answerFrame = page.frameLocator('iframe[data-side="answer"]:visible');
    const scrolled = await answerFrame.locator('html').evaluate((element) => {
      const view = element.ownerDocument.defaultView!;
      view.scrollTo(0, 420);
      return {
        maxScroll: element.scrollHeight - element.clientHeight,
        top: Math.max(element.scrollTop, view.scrollY),
      };
    });
    expect(scrolled.maxScroll).toBeGreaterThan(100);
    expect(scrolled.top).toBeGreaterThan(50);
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeLessThan(2);

    await page.getByTestId('roam-flip').click();
    await expect.poll(() => frameHeight('question')).toBeGreaterThan(0);
    expect(Math.abs((await frameHeight('question')) - questionHeight)).toBeLessThan(2);
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeLessThan(2);
    await expect.poll(box).toEqual(front);
    expect(Math.abs(front.y + front.height - size.height)).toBeLessThan(1);
    if (size.width < 768) {
      const narrowCard = (await page.getByTestId('roam-card').boundingBox())!;
      const narrowPrev = (await page.getByTestId('roam-drag-prev').boundingBox())!;
      const narrowNext = (await page.getByTestId('roam-drag-next').boundingBox())!;
      expect(narrowCard.x).toBeGreaterThanOrEqual(48);
      expect(narrowCard.x + narrowCard.width).toBeLessThanOrEqual(size.width - 48);
      expect(narrowPrev.x + narrowPrev.width).toBeLessThanOrEqual(narrowCard.x - 4);
      expect(narrowNext.x).toBeGreaterThanOrEqual(narrowCard.x + narrowCard.width + 4);
      await expect(page.getByTestId('sidebar-drawer-trigger')).toHaveCount(0);
      await expect(page.getByTestId('roam-focus-progress')).toHaveText('1 / 1');
      await page.getByTestId('roam-focus-exit').click();
      await expect(page.getByTestId('sidebar-drawer-trigger')).toBeVisible();
    }
  }
});

test('switching to a slow deck keeps the current card and controls in place until the new card arrives', async ({ page }) => {
  await signIn(page);
  const createDeck = async (name: string) => {
    const { status, json } = await api(page, 'POST', '/api/v1/decks', { name });
    expect(status).toBe(201);
    const { id } = json as { id: string };
    const type = await api(page, 'POST', `/api/v1/decks/${id}/note-types`, { stock_id: 'engram:basic' });
    expect(type.status).toBe(201);
    const note = await api(page, 'POST', `/api/v1/decks/${id}/notes`, {
      notes: [{ note_type: (type.json as { id: string }).id, fields: { front: name, back: 'Answer' } }],
    });
    expect(note.json).toMatchObject({ created: 1 });
    return id;
  };
  const first = await createDeck('First stable deck');
  const second = await createDeck('Second slow deck');
  await page.goto(`/roam?deck=${first}&focus=0`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(question).toHaveText('First stable deck');
  const frame = await page.locator('iframe[data-card-frame]:visible').elementHandle();
  let release!: () => void;
  const hold = new Promise<void>((resolve) => { release = resolve; });
  const request = page.waitForRequest((r) => new URL(r.url()).pathname === `/api/v1/decks/${second}/preview/cards`);
  await page.route(`**/api/v1/decks/${second}/preview/cards?*`, async (route) => {
    await hold;
    await route.continue();
  });
  try {
    await page.getByTestId('roam-deck').click();
    await page.getByRole('option', { name: 'Second slow deck' }).click();
    await request;
    await expect(page.getByTestId('roam-loading')).toBeHidden({ timeout: 2500 });
    await expect(page.getByTestId('roam-card-loading')).toHaveCSS('opacity', '1');
    await expect(question).toHaveText('First stable deck');
    expect(await frame!.evaluate((element) => element.isConnected)).toBe(true);
    await expect(page.getByTestId('roam-controls')).toBeVisible();
    await expect(page.getByTestId('roam-flip')).toBeDisabled();
    await expect(page.getByTestId('roam-focus-enter')).toBeDisabled();
  } finally {
    release();
  }
  await expect(question).toHaveText('Second slow deck');
  await expect(page.getByTestId('roam-flip')).toBeEnabled();
  expect(await frame!.evaluate((element) => element.isConnected)).toBe(false);
});


test('roaming prefetches the next page and shares the request when the reader advances before it resolves', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Paged roaming' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: Array.from({ length: 21 }, (_, i) => ({
      note_type: (type.json as { id: string }).id,
      fields: { front: `Paged card ${i + 1}`, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 21 });

  let release!: () => void;
  const hold = new Promise<void>((resolve) => { release = resolve; });
  let pageTwoRequests = 0;
  const isPageTwo = (url: URL) => url.pathname === path + '/preview/cards' && url.searchParams.get('page') === '2';
  const prefetched = page.waitForRequest((request) => isPageTwo(new URL(request.url())));
  await page.route(isPageTwo, async (route) => {
    pageTwoRequests++;
    await hold;
    await route.continue();
  });
  try {
    await page.goto(`/roam?deck=${id}&order=created&at=20`);
    const face = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
    await expect(face).toHaveText('Paged card 20');
    await prefetched;
    await page.getByTestId('roam-next').click();
    await expect(page.getByTestId('roam-card-loading')).toHaveCSS('opacity', '1');
    await expect(face).toHaveText('Paged card 20');
  } finally {
    release();
  }
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Paged card 21');
  expect(pageTwoRequests).toBe(1);
  await expect(page.getByTestId('roam-card-loading')).toBeHidden();
});

test('roaming starts the sandbox in parallel and shows one card before the background batch', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Fast start deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: ['First face', 'Second face', 'Third face'].map((front) => ({
      note_type: (type.json as { id: string }).id, fields: { front, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 3 });

  let releaseDecks!: () => void;
  let releaseFirst!: () => void;
  let releaseBatch!: () => void;
  const holdDecks = new Promise<void>((resolve) => { releaseDecks = resolve; });
  const holdFirst = new Promise<void>((resolve) => { releaseFirst = resolve; });
  const holdBatch = new Promise<void>((resolve) => { releaseBatch = resolve; });
  let single = 0;
  let batch = 0;
  let frameRequests = 0;
  page.on('request', (request) => {
    if (new URL(request.url()).pathname.startsWith('/card-frame/')) frameRequests++;
  });
  await page.route((url) => url.pathname === '/api/v1/decks', async (route) => {
    await holdDecks;
    await route.continue();
  });
  await page.route((url) => url.pathname === path + '/preview/cards', async (route) => {
    if (new URL(route.request().url()).searchParams.get('per_page') === '1') {
      single++;
      await holdFirst;
    } else {
      batch++;
      await holdBatch;
    }
    await route.continue();
  });

  try {
    await page.goto(`/roam?deck=${id}&order=custom`, { waitUntil: 'commit' });
    await expect.poll(() => single, { timeout: 4000 }).toBe(1);
    await expect.poll(() => frameRequests).toBe(1);
    expect(batch).toBe(0);
    const bootFrame = await page.locator('iframe[data-card-frame]').elementHandle();
    releaseDecks();
    releaseFirst();
    const face = page.frameLocator('iframe[data-card-frame]:visible').locator('#qa');
    await expect(face).toHaveText('First face');
    expect(await bootFrame!.evaluate((element) => element.isConnected)).toBe(true);
    await expect.poll(() => batch).toBe(1);
    await expect(face).toHaveText('First face');
    releaseBatch();
    const warm = page.getByTestId('roam-warm-frame').locator('iframe').contentFrame().locator('#qa');
    await expect(warm).toHaveText('Second face');
    await page.getByTestId('roam-next').click();
    await expect(face).toHaveText('Second face');
  } finally {
    releaseDecks();
    releaseFirst();
    releaseBatch();
  }
});


test('the floating directory follows custom question order without moving the reading layout', async ({ page }) => {
  await page.setViewportSize({ width: 1800, height: 900 });
  await signIn(page);
  await page.goto('/settings');
  const directoryMode = page.getByTestId('settings-roam-directory');
  await expect(directoryMode).toHaveText(/Compact|简略模式/);
  await directoryMode.click();
  await page.getByRole('option', { name: /Detailed|详细模式/ }).click();
  const created = await api(page, 'POST', '/api/v1/decks', { name: 'Question preview deck' });
  expect(created.status).toBe(201);
  const { id } = created.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  const notes = await api(page, 'POST', path + '/notes', {
    notes: Array.from({ length: 24 }, (_, i) => ({
      note_type: (type.json as { id: string }).id,
      fields: { front: `<strong>Question ${i + 1}</strong>`, back: `Hidden answer ${i + 1}` },
      tags: i === 0 ? [] : ['included', i < 20 ? 'A Storage::Pages' : 'Z Logs::Redo'],
    })),
  });
  expect(notes.json).toMatchObject({ created: 24 });
  const list = await api(page, 'GET', path + '/notes?per_page=100');
  const ids = Object.fromEntries((list.json as { notes: { id: string; fields: { front: string } }[] }).notes
    .map(({ id, fields }) => [fields.front, id]));
  const moved = await api(page, 'POST', path + '/notes/reorder', {
    note_id: ids['<strong>Question 3</strong>'], target_id: ids['<strong>Question 2</strong>'], placement: 'before',
  });
  expect(moved.status).toBe(204);
  const interleaved = await api(page, 'POST', path + '/notes/reorder', {
    note_id: ids['<strong>Question 22</strong>'], target_id: ids['<strong>Question 2</strong>'], placement: 'before',
  });
  expect(interleaved.status).toBe(204);
  await page.goto(`/roam?deck=${id}&tag=included&order=custom`);
  const card = page.getByTestId('roam-card');
  const controls = page.getByTestId('roam-controls');
  await expect(card).toBeVisible();
  const [cardBefore, controlsBefore] = await Promise.all([card.boundingBox(), controls.boundingBox()]);
  expect(controlsBefore!.y).toBeGreaterThanOrEqual(cardBefore!.y + cardBefore!.height);
  expect(controlsBefore!.y + controlsBefore!.height).toBeGreaterThan(850);
  expect(Math.abs(controlsBefore!.x + controlsBefore!.width / 2 - cardBefore!.x - cardBefore!.width / 2)).toBeLessThan(1);
  await page.getByTestId('roam-questions').click({ timeout: 4000 });
  const picker = page.getByTestId('roam-questions-drawer');
  await expect(picker).toHaveAttribute('data-placement', 'beside');
  await expect(picker.getByTestId('roam-question-summary').first()).toHaveText('Question 3');
  await expect(picker.getByTestId('roam-question-2')).toHaveText('Question 22');
  await expect(picker.getByTestId('roam-question-category')).toHaveText(['A Storage', 'Pages', 'Z Logs', 'Redo']);
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(23);
  const currentQuestion = picker.getByTestId('roam-question-1');
  await expect(currentQuestion).toHaveAttribute('aria-current', 'true');
  const currentCategory = picker.getByRole('button', { name: 'Pages', exact: true });
  await currentCategory.hover();
  await expect(currentCategory).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const [categoryRow, questionRow] = await Promise.all([currentCategory.boundingBox(), currentQuestion.boundingBox()]);
  expect(questionRow!.y).toBeGreaterThan(categoryRow!.y + categoryRow!.height);
  await expect(card).toBeVisible();
  const [cardBox, directoryBox] = await Promise.all([card.boundingBox(), picker.boundingBox()]);
  expect(directoryBox!.x).toBeGreaterThanOrEqual(cardBox!.x + cardBox!.width);
  expect(directoryBox!.width).toBeCloseTo(320, 0);
  expect(directoryBox!.x + directoryBox!.width).toBeLessThan(1800);
  await page.setViewportSize({ width: 1700, height: 900 });
  await expect.poll(async () => (await picker.boundingBox())?.width).toBeLessThan(320);
  const resizedDirectory = (await picker.boundingBox())!;
  expect(resizedDirectory.x + resizedDirectory.width).toBeLessThan(1700);
  await page.setViewportSize({ width: 1800, height: 900 });
  const [wideExit, wideToggle] = await Promise.all([
    page.getByTestId('roam-focus-exit').boundingBox(), page.getByTestId('roam-questions').boundingBox(),
  ]);
  expect(wideToggle!.x).toBeGreaterThan(wideExit!.x + wideExit!.width);
  expect(wideToggle!.y).toBeCloseTo(wideExit!.y, 0);
  expect(cardBox).toEqual(cardBefore);
  expect(await controls.boundingBox()).toEqual(controlsBefore);
  await expect(picker.getByTestId('roam-question-prev-page')).toHaveCount(0);
  await expect(picker.getByTestId('roam-question-next-page')).toHaveCount(0);
  await expect(picker).not.toContainText('Hidden answer');
  await expect(picker.locator('strong, iframe')).toHaveCount(0);
  const search = picker.getByRole('searchbox');
  const searchButton = picker.getByTestId('roam-questions-search-toggle');
  await expect(search).toHaveCount(0);
  await searchButton.click();
  await expect(search).toBeFocused();
  await search.fill('no such question');
  await expect(picker.getByRole('status')).toHaveText(/No matching questions|没有匹配的题目/);
  await searchButton.click();
  await expect(search).toHaveCount(0);
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(23);
  const logs = picker.getByRole('button', { name: 'Z Logs', exact: true });
  await logs.click();
  await expect(logs).toHaveAttribute('aria-expanded', 'false');
  await expect(picker.getByTestId('roam-question-22')).toHaveCount(0);
  await searchButton.click();
  await search.fill('  QUESTION 23  ');
  await expect(picker.getByTestId('roam-question-category')).toHaveText(['Z Logs', 'Redo']);
  await expect(picker.getByTestId('roam-question-summary')).toHaveText(['Question 23']);
  await picker.getByTestId('roam-question-22').click();
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Question 23');
  await expect(page).toHaveURL((url) => url.searchParams.get('tag') === 'included' && url.searchParams.get('at') === '22');
  await expect(picker.getByTestId('roam-question-22')).toHaveAttribute('aria-current', 'true');
  await searchButton.click();
  await expect(logs).toHaveAttribute('aria-expanded', 'false');
  await logs.click();
  await expect(logs).toHaveAttribute('aria-expanded', 'true');
  await expect(picker.getByTestId('roam-question-22')).toHaveAttribute('aria-current', 'true');
  await picker.getByTestId('roam-questions-close').click();
  await expect(picker).toHaveCount(0);
  await expect(page.getByTestId('roam-questions')).toBeFocused();
  await page.setViewportSize({ width: 1280, height: 800 });
  const [compactCard, compactControls] = await Promise.all([card.boundingBox(), controls.boundingBox()]);
  const compactToggle = page.getByTestId('roam-questions-mobile');
  await expect(compactToggle.locator('span')).toBeVisible();
  await compactToggle.click();
  await expect(picker).toHaveAttribute('data-placement', 'popover');
  const [compactDirectory, compactButton] = await Promise.all([picker.boundingBox(), compactToggle.boundingBox()]);
  expect(compactDirectory!.x + compactDirectory!.width).toBeCloseTo(compactButton!.x + compactButton!.width, 0);
  expect(compactDirectory!.y).toBeGreaterThan(compactButton!.y + compactButton!.height);
  expect(compactDirectory!.y + compactDirectory!.height).toBeLessThanOrEqual(compactControls!.y);
  expect(await card.boundingBox()).toEqual(compactCard);
  expect(await controls.boundingBox()).toEqual(compactControls);
  await page.keyboard.press('Escape');
  await expect(picker).toHaveCount(0);
  await page.setViewportSize({ width: 440, height: 800 });
  const [narrowCard, narrowControls] = await Promise.all([card.boundingBox(), controls.boundingBox()]);
  expect(narrowCard!.width).toBeGreaterThan(340);
  expect(narrowControls!.y).toBeGreaterThanOrEqual(narrowCard!.y + narrowCard!.height);
  expect(narrowControls!.y + narrowControls!.height).toBeLessThanOrEqual(801);
  const mobileToggle = page.getByTestId('roam-questions-mobile');
  await mobileToggle.click();
  await expect(picker).toBeVisible();
  expect(await card.boundingBox()).toEqual(narrowCard);
  expect(await controls.boundingBox()).toEqual(narrowControls);
  const narrowDirectory = (await picker.boundingBox())!;
  expect(narrowDirectory.x).toBeGreaterThanOrEqual(0);
  await expect(mobileToggle.locator('span')).toBeHidden();
  await expect(mobileToggle).toHaveAccessibleName(/Question directory|题目目录/);
  expect(narrowDirectory.y + narrowDirectory.height).toBeLessThanOrEqual(narrowControls!.y);
  const toggleBox = (await mobileToggle.boundingBox())!;
  expect(toggleBox.y + toggleBox.height).toBeLessThan(narrowDirectory.y);
  expect(narrowDirectory.x + narrowDirectory.width).toBeCloseTo(toggleBox.x + toggleBox.width, 0);
  const focusExit = (await page.getByTestId('roam-focus-exit').boundingBox())!;
  expect(toggleBox.x).toBeGreaterThan(focusExit.x + focusExit.width);
  expect(toggleBox.y).toBeCloseTo(focusExit.y, 0);
  expect(toggleBox.x + toggleBox.width).toBeLessThanOrEqual(440);
  await expect(page.getByTestId('roam-flip')).toBeInViewport();
  await picker.getByTestId('roam-question-21').click();
  await expect(picker).toHaveCount(0);
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Question 21');

  await page.setViewportSize({ width: 1800, height: 900 });
  await page.goto(`/roam?deck=${id}&tag=included&focus=0`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(question).toHaveText('Question 3');
  const fullScreen = page.getByTestId('roam-focus-enter');
  for (const width of [1800, 440]) {
    await page.setViewportSize({ width, height: 900 });
    const directory = page.getByTestId(width === 1800 ? 'roam-questions' : 'roam-questions-mobile');
    await expect(directory).toBeVisible();
    const [fullScreenBox, directoryButtonBox] = await Promise.all([fullScreen.boundingBox(), directory.boundingBox()]);
    expect(directoryButtonBox!.x).toBeGreaterThan(fullScreenBox!.x + fullScreenBox!.width);
    expect(directoryButtonBox!.y).toBeCloseTo(fullScreenBox!.y, 0);
    expect(directoryButtonBox!.x + directoryButtonBox!.width).toBeLessThanOrEqual(width);
    if (width === 440) {
      await expect(directory.locator('span')).toBeHidden();
      await directory.click();
      const popup = (await picker.boundingBox())!;
      expect(popup.x + popup.width).toBeCloseTo(directoryButtonBox!.x + directoryButtonBox!.width, 0);
      expect(popup.y).toBeGreaterThan(directoryButtonBox!.y + directoryButtonBox!.height);
      await picker.getByTestId('roam-questions-close').click();
    }
  }
  await page.setViewportSize({ width: 1800, height: 900 });
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Question 2');

  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /Custom order|自定义顺序/ }).click();
  await expect(question).toHaveText('Question 3');
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Question 22');
  await expect(page).toHaveURL(url => url.searchParams.get('order') === 'custom' && url.searchParams.get('at') === '2');
  await page.reload();
  await expect(question).toHaveText('Question 22');
  await page.getByTestId('roam-prev').click();
  await expect(question).toHaveText('Question 3');

  await page.goto(`/roam?deck=${id}&tag=included&focus=0&order=directory`);
  await expect(page.getByTestId('roam-order')).toContainText(/Directory order|目录顺序/);
  await page.goto(`/roam?deck=${id}&tag=included&focus=0`);
  await expect(page.getByTestId('roam-order')).toContainText(/Custom order|自定义顺序/);
  await expect(question).toHaveText('Question 3');
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Question 22');

  await page.goto('/settings');
  await expect(directoryMode).toHaveText(/Detailed|详细模式/);
  await directoryMode.click();
  await page.getByRole('option', { name: /Compact|简略模式/ }).click();
  await page.goto(`/roam?deck=${id}&tag=included&order=directory`);
  await expect(question).toHaveText('Question 3');
  await page.getByTestId('roam-questions').click();
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(0);
  await picker.getByRole('button', { name: 'Z Logs', exact: true }).click();
  await expect(question).toHaveText('Question 22');
  await searchButton.click();
  await search.fill('question');
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(20);
  await picker.getByTestId('roam-question-next-page').click();
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(3);
  await picker.getByTestId('roam-question-prev-page').click();
  await expect(picker.getByTestId('roam-question-summary')).toHaveCount(20);
  await search.fill('hidden answer');
  await expect(picker.getByRole('status')).toHaveText(/No matching questions|没有匹配的题目/);
  await search.fill('question 24');
  await picker.getByRole('button', { name: 'Question 24', exact: true }).click();
  await expect(question).toHaveText('Question 24');

  await page.addInitScript(() => {
    Object.defineProperty(window, '__ENGRAM_DESKTOP__', { value: true });
    localStorage.removeItem('engram-roam-directory-mode');
  });
  await page.goto('/settings');
  await expect(directoryMode).toHaveText(/Detailed|详细模式/);
});

test('full-screen switching keeps the toolbar and old card stable while the next sandbox boots', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Stable fullscreen switching' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: [
      { note_type: (type.json as { id: string }).id, fields: { front: 'Current stable face', back: 'Answer' } },
      { note_type: (type.json as { id: string }).id, fields: { front: '<p>Next stable face</p><video></video>', back: 'Answer' } },
    ],
  });
  expect(notes.json).toMatchObject({ created: 2 });

  let release!: () => void;
  const hold = new Promise<void>((resolve) => { release = resolve; });
  let block = false;
  let requestedAt: number | undefined;
  await page.route((url) => url.pathname.startsWith('/card-frame/'), async (route) => {
    if (block) {
      requestedAt ??= Date.now();
      await hold;
    }
    await route.continue();
  });

  const face = page.frameLocator('iframe[data-card-frame]:visible').locator('#qa');
  const questions = page.getByTestId('roam-questions-mobile');
  const edit = page.getByTestId('roam-edit');
  const progress = page.getByTestId('roam-focus-progress');
  try {
    await page.goto(`/roam?deck=${id}&focus=1`);
    await expect(face).toHaveText('Current stable face');
    await expect(questions).toBeEnabled();
    await expect(progress).toHaveText('1 / 2');
    const originalCard = await page.getByTestId('roam-card').boundingBox();
    block = true;
    await page.keyboard.press('ArrowRight');
    await expect.poll(() => requestedAt).toBeDefined();
    await expect(questions).toBeDisabled();
    await expect(edit).toBeDisabled();
    await expect(questions).toHaveCSS('opacity', '1', { timeout: 800 });
    await expect(edit).toHaveCSS('opacity', '1', { timeout: 800 });
    await expect(progress).toHaveText('1 / 2');
    // The old fallback swapped in the blank frame at two seconds, before it had rendered.
    await expect.poll(async () => ({ pastOldDeadline: Date.now() - requestedAt! > 2200, front: await face.textContent({ timeout: 400 }).catch(() => '') }), { timeout: 4000 })
      .toEqual({ pastOldDeadline: true, front: 'Current stable face' });
    expect(await page.getByTestId('roam-card').boundingBox()).toEqual(originalCard);
  } finally {
    release();
  }
  await expect(face).toHaveText('Next stable face');
  await expect(progress).toHaveText('2 / 2');
  await expect(questions).toBeEnabled();
});

test('roaming keeps both faces rendered and does not replace the front while the answer is still loading', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Fast two-sided card' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const apiDeck = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', apiDeck + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', apiDeck + '/notes', {
    notes: [{ note_type: (type.json as { id: string }).id, fields: { front: 'Cached question', back: 'Cached answer' } }],
  });
  expect(notes.json).toMatchObject({ created: 1 });

  let release!: () => void;
  const hold = new Promise<void>((resolve) => { release = resolve; });
  let frameRequests = 0;
  await page.route((url) => url.pathname.startsWith('/card-frame/'), async (route) => {
    if (++frameRequests === 2) await hold;
    await route.continue();
  });

  const front = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const answer = page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa');
  const flip = page.getByTestId('roam-flip');
  let questionFrame;
  try {
    await page.goto(`/roam?deck=${id}&focus=1`);
    await expect(front).toHaveText('Cached question');
    questionFrame = await page.locator('iframe[data-side="question"]:visible').elementHandle();
    await expect.poll(() => frameRequests, { timeout: 4000 }).toBe(2);
    await flip.click();
    await expect(front).toHaveText('Cached question');
    await expect(page.getByTestId('roam-card-loading')).toHaveCSS('opacity', '1');
  } finally {
    release();
  }

  await expect(answer).toContainText('Cached answer');
  const answerFrame = await page.locator('iframe[data-side="answer"]:visible').elementHandle();
  await flip.click();
  await expect(front).toHaveText('Cached question');
  expect(await questionFrame!.evaluate((el) => el.isConnected && getComputedStyle(el).visibility === 'visible')).toBe(true);
  await flip.click();
  await expect(answer).toContainText('Cached answer');
  expect(await answerFrame!.evaluate((el) => el.isConnected && getComputedStyle(el).visibility === 'visible')).toBe(true);
  expect(frameRequests).toBe(2);
  await expect(page.getByTestId('roam-card-loading')).toBeHidden();
});

test('roam checks cloze, Anki-style type-in and true-false without submitting a review', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam answer deck' });
  expect(deck.status).toBe(201);
  const deckId = (deck.json as { id: string }).id;
  const apiDeck = `/api/v1/decks/${deckId}`;
  for (const { definition, fields } of [
    { definition: { stock_id: 'engram:cloze' }, fields: { text: '{{c1::water}} and {{c1::fire}}' } },
    {
      definition: {
        name: 'Anki-style type-in',
        config: {
          kind: 'normal',
          fields: [{ id: 'f-front', name: 'Front' }, { id: 'f-back', name: 'Back' }],
          templates: [{ id: 'type-in', name: 'Card 1', qfmt: '{{Front}}{{type:Back}}', afmt: '{{Front}}<hr id=answer>{{type:Back}}' }],
        },
      },
      fields: { Front: 'Type the answer', Back: 'expected' },
    },
    { definition: { stock_id: 'engram:true_false' }, fields: { statement: 'Water is dry', answer: 'false' } },
  ]) {
    const type = await api(page, 'POST', apiDeck + '/note-types', definition);
    expect(type.status, JSON.stringify(type.json)).toBe(201);
    const note_type = (type.json as { id: string }).id;
    const note = await api(page, 'POST', apiDeck + '/notes', { notes: [{ note_type, fields }] });
    expect(note.json).toMatchObject({ created: 1 });
  }

  const posts: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (request.method() === 'POST' && path.startsWith('/api/')) posts.push(path);
  });
  await page.goto(`/roam?deck=${deckId}&order=created`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  const answer = page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa');
  const flip = page.getByTestId('roam-flip');
  const blanks = question.locator('input.answer-input');
  const submit = page.getByTestId('roam-card').getByTestId('roam-submit-answer');

  // Showing the answer without an attempt uses the locally available back face.
  await expect(blanks).toHaveCount(2);
  await expect(submit).toBeVisible();
  await submit.click();
  await expect(page.getByTestId('roam-need-answer')).toBeVisible();
  expect(posts).toEqual([]);
  await flip.click();
  await expect(answer).toContainText('water');
  await expect(page.getByTestId('roam-answer-feedback')).toHaveCount(0);
  expect(posts).toEqual([]);
  await flip.click();
  await blanks.nth(0).fill('water');
  await blanks.nth(1).fill('wrong');
  await submit.click();
  await expect(page.getByTestId('roam-answer-feedback')).toContainText('50%');
  await expect(answer.locator('.answer-breakdown [data-correct="true"]')).toHaveText('water');
  await expect(answer.locator('.answer-breakdown [data-correct="false"]')).toHaveText('fire');
  await expect(submit).toHaveCount(0);

  await flip.click();
  await expect(blanks.nth(0)).toHaveValue('water');
  await blanks.nth(1).fill('fire');
  await blanks.nth(1).press('Enter');
  await expect(page.getByTestId('roam-answer-feedback')).toContainText('100%');
  await page.getByTestId('roam-next').click();
  await expect(page.getByTestId('roam-answer-feedback')).toHaveCount(0);
  await question.locator('#typeans').fill('expect');
  await flip.click();
  await expect(answer.locator('.typeMissed').last()).toHaveText('ed');
  await page.getByTestId('roam-next').click();
  await question.locator('input[value="false"]').check();
  await flip.click();
  await expect(page.getByTestId('roam-answer-feedback')).toContainText('100%');
  expect(posts).toEqual(Array(4).fill(`${apiDeck}/preview/answer`));

  await page.getByTestId('roam-prev').click();
  await expect(question.locator('#typeans')).toHaveValue('');
  await page.getByTestId('roam-prev').click();
  await expect(blanks.nth(0)).toHaveValue('');
});

test('roam shows the current note tags only on the back, including in full screen', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Roam card tags' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const type = await api(page, 'POST', `/api/v1/decks/${id}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note_type = (type.json as { id: string }).id;
  const tags = ['JVM::threads', 'C++'];
  const created = await api(page, 'POST', `/api/v1/decks/${id}/notes`, {
    notes: [
      { note_type, fields: { front: 'Tagged question', back: 'Answer' }, tags },
      { note_type, fields: { front: 'Untagged question', back: 'Answer' } },
    ],
  });
  expect(created.json).toMatchObject({ created: 2 });
  await page.goto(`/roam?deck=${id}&order=created`);
  const chips = page.getByTestId('roam-card-tags');
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Tagged question');
  await expect(chips).toHaveCount(0);
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await page.getByTestId('roam-flip').click();
  await expect(page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa')).toContainText('Answer');
  await expect(chips.getByRole('listitem')).toHaveText(tags);
  await page.getByTestId('roam-flip').click();
  await expect(chips).toHaveCount(0);
  await page.getByTestId('roam-next').click();
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Untagged question');
  await page.getByTestId('roam-flip').click();
  await expect(page.frameLocator('iframe[data-side="answer"]:visible').locator('#qa')).toContainText('Answer');
  await expect(chips).toHaveCount(0);
});

test('roam switches cards with directional paper motion and respects reduced motion', async ({ page }) => {
  await signIn(page);
  await page.addInitScript(() => {
    const animate = Element.prototype.animate;
    const slides: string[] = [];
    Object.defineProperty(window, 'roamSlides', { value: slides });
    Element.prototype.animate = function (frames, options) {
      if (this.getAttribute('data-testid') === 'roam-card' && Array.isArray(frames)) {
        slides.push(String(frames[0]?.transform));
      }
      return animate.call(this, frames, options);
    };
  });
  const created = await api(page, 'POST', '/api/v1/decks', { name: 'Slide motion deck' });
  expect(created.status).toBe(201);
  const { id } = created.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: ['First slide', 'Second slide'].map(front => ({ note_type: (type.json as { id: string }).id, fields: { front, back: 'Answer' } })),
  });
  expect(notes.json).toMatchObject({ created: 2 });
  const slides = () => page.evaluate(() => (window as unknown as Window & { roamSlides: string[] }).roamSlides);
  await page.goto('/settings');
  const tilt = page.getByTestId('settings-roam-tilt');
  await expect(tilt).toHaveText('0°');
  await tilt.click();
  await page.getByRole('option', { name: '4°', exact: true }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto(`/roam?deck=${id}&order=created`);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(question).toHaveText('First slide');
  expect(await slides()).toEqual([]);
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Second slide');
  await expect.poll(slides).toEqual([expect.stringMatching(/^translateX\([0-9.]+px\) rotate\(4deg\)/)]);
  await page.getByTestId('roam-prev').click();
  await expect(question).toHaveText('First slide');
  await expect.poll(slides).toEqual([expect.stringMatching(/^translateX\([0-9.]+px\)/), expect.stringMatching(/^translateX\(-[0-9.]+px\) rotate\(-4deg\)/)]);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.getByTestId('roam-next').click();
  await expect(question).toHaveText('Second slide');
  expect(await slides()).toHaveLength(2);
});

test('edge and all drag modes turn cards along a fan arc without taking card body interaction', async ({ page }) => {
  await signIn(page);
  const created = await api(page, 'POST', '/api/v1/decks', { name: 'Fan drag deck' });
  expect(created.status).toBe(201);
  const { id } = created.json as { id: string };
  const path = `/api/v1/decks/${id}`;
  const type = await api(page, 'POST', path + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const notes = await api(page, 'POST', path + '/notes', {
    notes: ['Drag first', 'Drag second', 'Drag third'].map(front => ({
      note_type: (type.json as { id: string }).id,
      fields: { front: `<p>${front}</p><pre>Selectable code example</pre>`, back: 'Answer' },
    })),
  });
  expect(notes.json).toMatchObject({ created: 3 });
  await page.goto(`/roam?deck=${id}&order=created`);
  const card = page.getByTestId('roam-card');
  const active = page.getByTestId('roam-active-frame');
  const preview = page.getByTestId('roam-swipe-frame');
  const face = page.getByTestId('roam-active-frame').locator('iframe[data-side="question"]').contentFrame();
  const neighborFace = preview.locator('iframe').contentFrame().locator('#qa > p');
  const hint = page.getByTestId('roam-swipe-hint');
  const nextHandle = page.getByTestId('roam-drag-next');
  const nextHint = page.getByTestId('roam-drag-next-hint');
  const header = page.getByTestId('roam-drag-header');
  const question = face.locator('#qa > p');
  await expect(question).toHaveText('Drag first');
  await expect(active).toHaveCount(1);
  await expect(preview).toHaveCount(0);
  await expect(page.getByTestId('roam-neighbor')).toHaveCount(0);
  await expect(page.getByTestId('roam-warm-frame').locator('iframe').contentFrame().locator('#qa > p')).toHaveText('Drag second');
  await expect(nextHandle).toBeVisible();
  // The default edge mode keeps the top header as ordinary card chrome.
  await expect(header).not.toHaveCSS('cursor', 'grab');
  await expect(header).not.toHaveAttribute('data-roam-drag-zone', 'header');
  await expect(nextHint).toHaveCSS('opacity', '0');
  await nextHandle.hover();
  await expect(nextHint).toHaveCSS('opacity', '1');
  await expect(nextHint).toContainText(/侧边把手|side handle/);
  const cardWidth = (await card.boundingBox())!.width;
  const shortDistance = Math.ceil(cardWidth * 0.25);
  const longDistance = Math.ceil(cardWidth * 0.45);
  const dragFrom = async (x: number, y: number, distance: number) => {
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + distance, y, { steps: 6 });
  };
  const dragHandle = async (testId: string, distance: number, verticalRatio = 0.5) => {
    const box = (await page.getByTestId(testId).boundingBox())!;
    await dragFrom(box.x + box.width / 2, box.y + box.height * verticalRatio, distance);
  };
  const motion = () => card.evaluate((el) => ({
    activeRotate: Number.parseFloat(el.style.getPropertyValue('--roam-active-rotate')) || 0,
    previewRotate: Number.parseFloat(el.style.getPropertyValue('--roam-preview-rotate')) || 0,
    previewOpacity: Number.parseFloat(el.style.getPropertyValue('--roam-preview-opacity')) || 0,
  }));
  const layers = async () => ({
    active: Number.parseInt(await active.evaluate((el) => getComputedStyle(el).zIndex), 10),
    preview: Number.parseInt(await preview.evaluate((el) => getComputedStyle(el).zIndex), 10),
  });
  const expectSheetsInsideStage = async () => {
    const stage = (await card.boundingBox())!;
    for (const locator of [active, preview]) {
      const sheet = (await locator.boundingBox())!;
      expect(sheet.y).toBeGreaterThanOrEqual(stage.y - 1);
      expect(sheet.y + sheet.height).toBeLessThanOrEqual(stage.y + stage.height + 1);
    }
  };

  // The default preference never turns the page from text inside the card.
  let box = (await question.boundingBox())!;
  await dragFrom(box.x + box.width / 2, box.y + box.height / 2, -longDistance);
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await expect(preview).toHaveCount(0);
  await page.mouse.up();
  await expect(question).toHaveText('Drag first');

  // Edge mode does not take the header or the empty side rail, only the visible handles.
  let headerBox = (await header.boundingBox())!;
  await dragFrom(headerBox.x + headerBox.width * 0.35, headerBox.y + headerBox.height / 2, -shortDistance);
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await page.mouse.up();
  await expect(question).toHaveText('Drag first');
  const cardBox = (await card.boundingBox())!;
  await dragFrom(cardBox.x + cardBox.width - 4, cardBox.y + cardBox.height - 24, -shortDistance);
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await page.mouse.up();
  await expect(question).toHaveText('Drag first');

  // The visible side handle drags, previews the target and snaps back below the threshold.
  await dragHandle('roam-drag-next', -shortDistance);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  const shortMotion = await motion();
  expect(shortMotion.activeRotate).toBeLessThan(-1);
  expect(shortMotion.previewRotate).toBeGreaterThan(1);
  expect(shortMotion.previewOpacity).toBe(1);
  await expect(hint).toHaveAttribute('data-armed', 'false');
  await expect(preview).toBeVisible();
  await expect(neighborFace).toHaveText('Drag second');
  expect((await layers()).active).toBeGreaterThan((await layers()).preview);
  expect(await page.getByTestId('roam-controls').evaluate((el) => Number.parseInt(getComputedStyle(el).zIndex, 10)))
    .toBeGreaterThan(await preview.evaluate((el) => Number.parseInt(getComputedStyle(el).zIndex, 10)));
  await expectSheetsInsideStage();
  await page.mouse.up();
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await expect(question).toHaveText('Drag first');
  await expect(preview).toHaveCount(0);
  expect(await active.evaluate((el) => getComputedStyle(el).transform)).toMatch(/^(none|matrix\(1, 0, 0, 1, 0, 0\))$/);

  // Reaching the threshold brings the incoming target forward, then commits on release.
  await dragHandle('roam-drag-next', -longDistance);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await expect(neighborFace).toHaveText('Drag second');
  expect(await active.evaluate((el) => getComputedStyle(el).transform)).not.toBe(
    await preview.evaluate((el) => getComputedStyle(el).transform),
  );
  expect((await layers()).preview).toBeGreaterThan((await layers()).active);
  await expectSheetsInsideStage();
  await page.mouse.up();
  await expect(question).toHaveText('Drag second');
  await expect(preview).toHaveCount(0);

  await dragHandle('roam-drag-prev', longDistance);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await expect(neighborFace).toHaveText('Drag first');
  await page.mouse.up();
  await expect(question).toHaveText('Drag first');
  await expect(preview).toHaveCount(0);

  // At the first card, dragging toward the previous side gives resistance and no preview.
  await dragHandle('roam-drag-next', longDistance);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(hint).toHaveCount(0);
  await expect(preview).toHaveCount(0);
  expect((await motion()).activeRotate).toBeGreaterThan(0);
  await page.mouse.up();
  await expect(question).toHaveText('Drag first');
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await expect(page.getByTestId('roam-focus-progress')).toHaveText('1 / 3');

  // Drag area, distance and tilt are device preferences.
  await page.goto('/settings');
  const dragArea = page.getByTestId('settings-roam-drag-area');
  const distance = page.getByTestId('settings-roam-swipe');
  const tilt = page.getByTestId('settings-roam-tilt');
  await expect(dragArea).toHaveText(/边缘模式|Edge mode/);
  await expect(distance).toHaveText('40%');
  await expect(tilt).toHaveText('0°');
  await dragArea.click();
  await page.getByRole('option', { name: /^(全部模式|All mode)$/ }).click();
  await distance.click();
  await page.getByRole('option', { name: '20%', exact: true }).click();
  await tilt.click();
  await page.getByRole('option', { name: '4°', exact: true }).click();
  await page.reload();
  await expect(dragArea).toHaveText(/全部模式|All mode/);
  await expect(distance).toHaveText('20%');
  await expect(tilt).toHaveText('4°');
  const shortAllDistance = Math.ceil(cardWidth * 0.15);

  // All mode adds the top header and the whole side rails; the body remains interactive.
  await page.goto(`/roam?deck=${id}&order=created&at=2`);
  await expect(question).toHaveText('Drag second');
  await expect(header).toHaveCSS('cursor', 'grab');
  await expect(header).toHaveAttribute('data-roam-drag-zone', 'header');
  await expect(nextHandle).toBeVisible();
  box = (await question.boundingBox())!;
  await dragFrom(box.x + box.width / 2, box.y + box.height / 2, -shortDistance);
  await expect(card).not.toHaveAttribute('data-roam-dragging', 'true');
  await expect(preview).toHaveCount(0);
  await page.mouse.up();
  await expect(question).toHaveText('Drag second');

  headerBox = (await header.boundingBox())!;
  await dragFrom(headerBox.x + headerBox.width * 0.35, headerBox.y + headerBox.height / 2, -shortAllDistance);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(neighborFace).toHaveText('Drag third');
  await page.mouse.up();
  await expect(question).toHaveText('Drag second');
  await expect(preview).toHaveCount(0);

  // The whole right rail below the header starts a drag, not only its centre pill.
  await dragHandle('roam-drag-next', -shortAllDistance, 0.9);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(neighborFace).toHaveText('Drag third');
  const shortAllMotion = await motion();
  expect(shortAllMotion.activeRotate).toBeLessThan(-1);
  await page.mouse.up();
  await expect(question).toHaveText('Drag second');
  await expect(preview).toHaveCount(0);

  // The header can also cross the threshold, while preserving its Edit button.
  await dragFrom(headerBox.x + headerBox.width * 0.35, headerBox.y + headerBox.height / 2, -longDistance);
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await expect(neighborFace).toHaveText('Drag third');
  expect((await layers()).preview).toBeGreaterThan((await layers()).active);
  await page.mouse.up();
  await expect(question).toHaveText('Drag third');
  await expect(preview).toHaveCount(0);

  // The full left rail in all mode can pull the previous card back.
  const handleBox = (await nextHandle.boundingBox())!;
  const handleX = handleBox.x + handleBox.width / 2;
  const handleY = handleBox.y + handleBox.height / 2;
  await dragHandle('roam-drag-prev', longDistance, 0.9);
  await expect(card).toHaveAttribute('data-roam-dragging', 'true');
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await expect(neighborFace).toHaveText('Drag second');
  const tiltedMotion = await motion();
  expect(tiltedMotion.activeRotate).toBeGreaterThan(4);
  expect(tiltedMotion.previewRotate).toBeLessThan(0);
  await page.mouse.up();
  await expect(question).toHaveText('Drag second');
  await expect(preview).toHaveCount(0);

  // Dragging the centre handle to the next card and reversing before release flips the preview.
  await dragFrom(handleX, handleY, -longDistance);
  await expect(neighborFace).toHaveText('Drag third');
  await expect(preview).toBeVisible();
  await page.mouse.move(handleX + longDistance, handleY, { steps: 10 });
  await expect(neighborFace).toHaveText('Drag first');
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await page.mouse.move(handleX - shortDistance, handleY, { steps: 10 });
  await expect(neighborFace).toHaveText('Drag third');
  await page.mouse.up();
  await expect(question).toHaveText('Drag third');
  await expect(preview).toHaveCount(0);
  await expect(active).toHaveCount(1);

  // Dispatch trusted touch input, as the iOS simulator does when dragging a rail.
  const cdp = await page.context().newCDPSession(page);
  const leftRail = (await page.getByTestId('roam-drag-prev').boundingBox())!;
  const x = Math.round(leftRail.x + leftRail.width / 2);
  const y = Math.round(leftRail.y + leftRail.height / 2);
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] });
  for (const fraction of [0.25, 0.5, 0.75, 1]) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x + longDistance * fraction, y }] });
  }
  await expect(hint).toHaveAttribute('data-armed', 'true');
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  await expect(question).toHaveText('Drag second');
  await cdp.detach();

  // Clicking Edit inside the draggable header still opens the card editor rather than dragging.
  await page.getByTestId('roam-edit').click();
  await expect(page.getByTestId('note-editor-form')).toBeVisible();
});
