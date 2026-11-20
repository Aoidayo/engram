import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('the deck QA article follows tag and card order, reveals answers in frames, and does not study', async ({ page }) => {
  await page.setViewportSize({ width: 1240, height: 950 });
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'MySQL QA' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/decks/${id}`;
  const endpoint = `/api/v1${path}`;
  const type = await api(page, 'POST', `${endpoint}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const { id: noteType } = type.json as { id: string };
  const first = 'Mysql::Pages';
  const second = 'Mysql::索引';
  const tags = ['Legacy', second];
  const notes = await api(page, 'POST', `${endpoint}/notes`, {
    notes: [
      { note_type: noteType, fields: { front: 'Q: First on pages?', back: '<div style="min-height: 980px">First answer</div>' }, tags: [first] },
      { note_type: noteType, fields: { front: 'Second on pages?', back: '<pre><code class="language-sql">SELECT 1;</code></pre>' }, tags: [first] },
      { note_type: noteType, fields: { front: 'Index question?', back: '<div style="min-height: 980px"><table><thead><tr><th>Plan</th></tr></thead><tbody><tr><td>Range scan</td></tr></tbody></table></div>' }, tags },
      { note_type: noteType, fields: { front: 'Other question?', back: 'Other answer' } },
    ],
  });
  expect(notes.json).toMatchObject({ created: 4 });
  const list = await api(page, 'GET', `${endpoint}/notes`);
  const ids = Object.fromEntries((list.json as { notes: { id: string; fields: { front: string } }[] }).notes.map((note) => [note.fields.front, note.id]));
  const reordered = await api(page, 'POST', `${endpoint}/notes/reorder`, {
    note_id: ids['Second on pages?'], target_id: ids['Q: First on pages?'], placement: 'before',
  });
  expect(reordered.status).toBe(204);

  await page.goto(path);
  await page.getByTestId('deck-tag-list-open').click();
  const picker = page.getByTestId('deck-tag-list-dialog');
  await picker.getByRole('button', { name: /^(Expand|展开) Mysql$/ }).click();
  const handle = picker.locator(`[data-tag-row="${second}"] button[draggable="true"]`);
  // Move the second branch ahead of Pages, overriding the default order.
  await handle.press('ArrowUp');
  await page.keyboard.press('Escape');
  const writes: string[] = [];
  page.on('request', (r) => {
    if (r.url().includes('/api/') && !['GET', 'HEAD'].includes(r.method())) writes.push(r.url());
  });
  await page.getByTestId('deck-qa-open').click();
  await expect(page).toHaveURL(`${path}/qa`);
  await expect(page.getByTestId('deck-qa-title')).toHaveText('MySQL QA');
  const toc = page.getByTestId('qa-toc').filter({ visible: true });
  const tocToggle = page.getByTestId('qa-toc-toggle');
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'false');
  await expect(toc).toBeHidden();
  const article = page.getByTestId('deck-qa').locator('article');
  const readingWidth = (await article.boundingBox())!.width;
  await tocToggle.click();
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'true');
  await expect(toc).toBeVisible();
  expect((await article.boundingBox())!.width).toBeLessThan(readingWidth);
  await expect(toc.getByRole('link')).toHaveText(['Mysql', '索引', 'Pages', /Untagged|未分类/]);
  const firstActive = toc.locator('[aria-current="location"]');
  await expect(firstActive).toHaveText('Mysql');
  await expect(firstActive).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  expect(await firstActive.evaluate((link) => getComputedStyle(link, '::before').opacity)).toBe('1');
  const qa = page.getByTestId('deck-qa');
  await expect(qa.getByTestId('qa-item')).toHaveCount(4);
  await expect(qa.getByTestId('qa-item').locator('button')).toHaveText(['Q: Index question?', 'Q: Second on pages?', 'Q: First on pages?', 'Q: Other question?']);
  const answers = qa.locator('iframe[data-side="answer"]');
  await expect(answers).toHaveCount(4);
  await expect(answers.filter({ visible: true })).toHaveCount(0);

  const question = qa.getByRole('button', { name: 'Second on pages?' });
  const row = qa.getByTestId('qa-item').filter({ hasText: 'Second on pages?' });
  const frame = row.frameLocator('iframe[data-side="answer"]');
  const index = qa.getByTestId('qa-item').filter({ hasText: 'Index question?' }).frameLocator('iframe[data-side="answer"]');
  // All face documents, including the currently collapsed answers, render content before any reveal.
  await expect(frame.locator('pre code.hljs')).toContainText('SELECT 1;');
  await expect(index.locator('table')).toContainText('Range scan');
  await expect(answers.first()).toBeHidden();
  await frame.locator('#qa').evaluate((el) => { el.setAttribute('data-test-preloaded', 'retained'); });

  await toc.getByRole('link', { name: 'Pages', exact: true }).click();
  await expect(page).toHaveURL((url) => decodeURIComponent(url.hash) === '#tag-Mysql::Pages');
  const current = toc.locator('[aria-current="location"]');
  await expect(current).toHaveText('Pages');
  const aligned = await question.evaluate((button) => {
    const svg = button.querySelector('svg')!.getBoundingClientRect();
    const marker = button.querySelector('span.shrink-0')!.getBoundingClientRect();
    return Math.abs((svg.top + svg.height / 2) - (marker.top + marker.height / 2));
  });
  expect(aligned).toBeLessThanOrEqual(1);
  await question.click();
  await expect(question).toHaveAttribute('aria-expanded', 'true');
  await expect(frame.locator('#qa')).toHaveAttribute('data-test-preloaded', 'retained');
  await expect(frame.locator('pre code.hljs')).toBeVisible();
  await expect(frame.locator('#qa')).not.toContainText('Second on pages?');
  await expect(qa.getByText('SELECT 1;', { exact: true })).toHaveCount(0);

  await qa.getByTestId('qa-toggle-all').click();
  await expect(qa.getByTestId('qa-item').locator('button[aria-expanded="true"]')).toHaveCount(4);
  await expect(index.locator('table')).toBeVisible();
  async function scrollChapter(id: string, delta = 0) {
    await page.evaluate(({ targetId, offset }) => {
      const heading = document.getElementById(targetId)!;
      const padding = parseFloat(getComputedStyle(heading).scrollMarginTop) || 0;
      window.scrollTo(0, window.scrollY + heading.getBoundingClientRect().top - padding + offset);
    }, { targetId: id, offset: delta });
  }
  await scrollChapter('tag-Mysql::索引');
  await expect(current).toHaveText('索引');
  await scrollChapter('tag-Mysql::索引', 120);
  await expect(current).toHaveText('索引'); // No heading is visible in the middle of the long answer.
  await scrollChapter('tag-Mysql::Pages', -250);
  await expect(current).toHaveText('Pages'); // The first visible heading wins before it reaches the top.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect(current).toHaveText(/Untagged|未分类/);
  await expect(qa.getByTestId('qa-face-loading')).toHaveCount(0);
  await page.setViewportSize({ width: 1240, height: 1750 });
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect(current).toHaveText('Pages'); // At the bottom, do not skip the highest visible heading.
  await page.setViewportSize({ width: 1240, height: 950 });

  const longQuestion = qa.getByRole('button', { name: 'First on pages?' });
  await scrollChapter('tag-Mysql::Pages');
  const topBefore = (await longQuestion.boundingBox())!.y;
  await longQuestion.click();
  await expect(longQuestion).toHaveAttribute('aria-expanded', 'false');
  await expect.poll(async () => Math.abs((await longQuestion.boundingBox())!.y - topBefore)).toBeLessThanOrEqual(1);
  await longQuestion.click();
  await expect(longQuestion).toHaveAttribute('aria-expanded', 'true');
  await expect.poll(async () => Math.abs((await longQuestion.boundingBox())!.y - topBefore)).toBeLessThanOrEqual(1);

  const fullscreen = qa.getByTestId('qa-focus-toggle');
  const sidebar = page.getByTestId('app-sidebar');
  const stableWidth = (await article.boundingBox())!.width;
  await expect(sidebar).toBeVisible();
  await fullscreen.click();
  await expect(sidebar).toBeHidden();
  await expect(fullscreen).toHaveAccessibleName(/Exit full screen|退出全屏/);
  await expect(toc).toBeVisible();
  expect(Math.abs((await article.boundingBox())!.width - stableWidth)).toBeLessThanOrEqual(1);
  await scrollChapter('tag-Mysql::Pages');
  const stablePosition = (await longQuestion.boundingBox())!.y;
  const toolbar = qa.getByTestId('qa-reader-toolbar');
  await expect.poll(async () => Math.abs((await toolbar.boundingBox())!.y)).toBeLessThanOrEqual(1);
  await expect(toolbar.getByTestId('qa-focus-back')).toHaveAttribute('href', path);
  await expect(toolbar.locator('button, a')).toHaveCount(3);
  await expect(toolbar.getByTestId('qa-toggle-all')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(sidebar).toBeVisible();
  await expect.poll(async () => (await toolbar.boundingBox())!.y).toBeLessThan(0);
  await expect.poll(async () => Math.abs((await longQuestion.boundingBox())!.y - stablePosition)).toBeLessThanOrEqual(1);
  await expect(longQuestion).toHaveAttribute('aria-expanded', 'true');

  await fullscreen.click();
  await tocToggle.click();
  await expect(toc).toBeHidden();
  await expect(sidebar).toBeHidden();
  await tocToggle.click();
  await expect(toc).toBeVisible();
  await frame.locator('pre code').click();
  await expect(row.locator('iframe[data-side="answer"]')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(sidebar).toBeVisible();
  await expect(frame.locator('#qa')).toHaveAttribute('data-test-preloaded', 'retained');

  await qa.getByTestId('qa-toggle-all').click();
  await expect(answers).toHaveCount(4);
  await expect(answers.filter({ visible: true })).toHaveCount(0);
  await expect(frame.locator('#qa')).toHaveAttribute('data-test-preloaded', 'retained');

  await fullscreen.click();
  await expect(sidebar).toBeHidden();
  await page.reload();
  await expect(qa.getByTestId('qa-item')).toHaveCount(4);
  await expect(sidebar).toBeHidden();
  await expect(fullscreen).toHaveAccessibleName(/Exit full screen|退出全屏/);
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'false');
  await page.keyboard.press('Escape');
  await expect(sidebar).toBeVisible();
  await page.reload();
  await expect(sidebar).toBeVisible();
  await expect(page).toHaveURL((url) => decodeURIComponent(url.hash) === '#tag-Mysql::Pages');
  await page.setViewportSize({ width: 390, height: 820 });
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'false');
  await tocToggle.click();
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'true');
  await qa.getByTestId('qa-toc').filter({ visible: true }).getByRole('link', { name: '索引', exact: true }).click();
  await expect(page).toHaveURL((url) => decodeURIComponent(url.hash) === '#tag-Mysql::索引');
  await expect(qa.getByTestId('qa-toc')).toBeHidden();
  await expect(tocToggle).toHaveAttribute('aria-expanded', 'false');
  const drawer = page.getByTestId('sidebar-drawer-trigger');
  const mobileQuestion = qa.getByRole('button', { name: 'Index question?' });
  await mobileQuestion.click();
  await expect(index.locator('table')).toBeVisible();
  await expect(drawer).toBeVisible();
  await fullscreen.click();
  await expect(drawer).toBeHidden();
  await scrollChapter('tag-Mysql::索引', 110);
  const mobileY = (await mobileQuestion.boundingBox())!.y;
  await expect.poll(async () => Math.abs((await toolbar.boundingBox())!.y)).toBeLessThanOrEqual(1);
  await tocToggle.click();
  await expect(qa.getByTestId('qa-toc')).toBeInViewport();
  const panel = qa.locator('#qa-toc-panel');
  await expect(panel).toHaveCSS('background-color', 'rgb(255, 255, 255)');
  await page.evaluate(() => document.documentElement.classList.add('dark'));
  await expect(panel).toHaveCSS('background-color', 'rgb(24, 24, 27)');
  await page.evaluate(() => document.documentElement.classList.remove('dark'));
  await expect.poll(async () => Math.abs((await mobileQuestion.boundingBox())!.y - mobileY)).toBeLessThanOrEqual(1);
  await tocToggle.click();
  await expect(qa.getByTestId('qa-toc')).toBeHidden();
  await fullscreen.click();
  await expect(drawer).toBeVisible();
  await expect.poll(async () => Math.abs((await mobileQuestion.boundingBox())!.y - mobileY)).toBeLessThanOrEqual(1);

  expect(writes).toEqual([]);
});

test('shows render progress and keeps the complete question collapsed until requested', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'QA render progress' });
  expect(deck.status).toBe(201);
  const path = '/decks/' + (deck.json as { id: string }).id;
  const endpoint = '/api/v1' + path;
  const type = await api(page, 'POST', endpoint + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note_type = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', endpoint + '/notes', { notes: [
    { note_type, fields: { front: '<p>Complete <strong>question</strong>?</p><pre><code>SELECT 1;</code></pre>', back: '<p>First answer</p>' } },
    { note_type, fields: { front: 'Second question?', back: 'Second answer' } },
  ] });
  expect(notes.json).toMatchObject({ created: 2 });

  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/card-frame/*', async (route) => {
    await gate;
    await route.continue();
  });
  await page.clock.install();
  await page.goto(path + '/qa', { waitUntil: 'domcontentloaded' });
  const progress = page.getByTestId('qa-render-progress');
  const rows = page.getByTestId('qa-item');
  const row = rows.first();
  try {
    await expect(progress).toHaveText(/0\s*\/\s*2/);
    await expect(rows.locator('iframe[data-side="question"]')).toHaveCount(0);
    await row.getByRole('button', { name: /Complete question/ }).click();
    const pending = row.getByTestId('qa-face-loading');
    await expect(pending).toBeVisible();
    await page.clock.fastForward(10_000);
    const retry = pending.getByRole('button', { name: 'Retry' });
    await expect(retry).toBeVisible();
    await retry.click();
    await expect(retry).toHaveCount(0);
  } finally {
    release();
  }

  await expect(progress).toHaveText(/All answers rendered.*2\s*\/\s*2/);
  await expect(row.getByTestId('qa-face-loading')).toHaveCount(0);
  await expect(row.locator('iframe[data-side="question"]')).toHaveCount(0);
  await row.getByText('View original question', { exact: true }).click();
  const original = row.frameLocator('iframe[data-side="question"]');
  await expect(original.locator('strong')).toHaveText('question');
  await expect(original.locator('pre code')).toHaveText('SELECT 1;');
  await expect(row.frameLocator('iframe[data-side="answer"]').locator('#qa')).toHaveText('First answer');
});
