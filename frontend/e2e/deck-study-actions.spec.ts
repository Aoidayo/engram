import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('deck study has direct, tagged and pause actions in one split control', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Study actions' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/decks/${id}`;
  await page.goto(path);

  const study = page.getByTestId('deck-start-review');
  const arrow = page.getByTestId('deck-study-menu');
  const roam = page.getByTestId('deck-roam-open');
  await expect(roam).toBeVisible();
  const style = await study.evaluate((link) => {
    const { backgroundColor, color } = getComputedStyle(link);
    // Get the resolved values from the same browser and theme as the other buttons.
    return { backgroundColor, color };
  });
  for (const button of [arrow, roam]) {
    await expect(button).toHaveCSS('background-color', style.backgroundColor);
    await expect(button).toHaveCSS('color', style.color);
  }
  const studyBox = (await study.boundingBox())!;
  const arrowBox = (await arrow.boundingBox())!;
  const roamBox = (await roam.boundingBox())!;
  expect(arrowBox.x).toBeCloseTo(studyBox.x + studyBox.width, 0);
  expect(roamBox.x).toBeGreaterThan(arrowBox.x + arrowBox.width);
  expect(roamBox.y).toBeCloseTo(studyBox.y, 0);

  const tagAction = page.getByTestId('deck-tag-review-open');
  const pauseAction = page.getByTestId('deck-pause-toggle');
  await expect(tagAction).toBeHidden();
  await expect(pauseAction).toBeHidden();
  await arrow.press('Enter');
  await expect(tagAction).toBeFocused();
  await expect(tagAction).toHaveAccessibleName(/^(Study by tag|按标签学习)$/);
  await tagAction.press('Enter');
  const tagDialog = page.getByTestId('deck-tag-review-dialog');
  await expect(tagDialog).toBeVisible();
  await expect(page.getByTestId('deck-tag-review-empty')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(tagDialog).toBeHidden();

  await arrow.click();
  await expect(pauseAction).toBeVisible();
  await pauseAction.click();
  await expect(page.getByTestId('deck-paused-hint')).toBeVisible();
  await arrow.click();
  await expect(pauseAction).toHaveAccessibleName(/^(Resume|恢复)$/);
  await pauseAction.click();
  await expect(page.getByTestId('deck-paused-hint')).toBeHidden();

  await study.click();
  await expect(page).toHaveURL((url) => url.pathname === '/review' && url.searchParams.get('deck') === id);
  await page.goto(path);
  await roam.click();
  await expect(page).toHaveURL((url) => url.pathname === '/roam' && url.searchParams.get('deck') === id);
});

test('the roaming arrow starts a tag-filtered session that survives changing order and reloading', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  await signIn(page);
  const created = await api(page, 'POST', '/api/v1/decks', { name: 'Tagged roaming' });
  expect(created.status).toBe(201);
  const { id } = created.json as { id: string };
  const path = `/decks/${id}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const noteType = (type.json as { id: string }).id;
  const notes = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: [
      { note_type: noteType, fields: { front: 'Included', back: 'Answer' }, tags: ['chosen'] },
      { note_type: noteType, fields: { front: 'Excluded', back: 'Answer' }, tags: ['chosen-extra'] },
    ],
  });
  expect(notes.json).toMatchObject({ created: 2 });
  await page.goto(path);
  const arrow = page.getByTestId('deck-roam-menu');
  const action = page.getByTestId('deck-tag-roam-open');
  await expect(action).toBeHidden();
  await arrow.click();
  await action.hover();
  await expect(arrow).toHaveAttribute('aria-expanded', 'true');
  await expect(action).toHaveAttribute('data-highlighted', '');
  await expect(action).toHaveCSS('background-color', 'rgb(80, 80, 87)');
  await action.click();
  const dialog = page.getByTestId('deck-tag-roam-dialog');
  const start = dialog.getByTestId('deck-tag-roam-start');
  await expect(start).toBeDisabled();
  await dialog.getByRole('checkbox', { name: 'chosen', exact: true }).click();
  await start.click();
  const scoped = (url: URL) => url.pathname === '/roam' && url.searchParams.get('deck') === id && url.searchParams.get('tag') === 'chosen';
  await expect(page).toHaveURL(scoped);
  const question = page.frameLocator('iframe[data-side="question"]:visible').locator('#qa');
  await expect(question).toHaveText('Included');
  await expect(page.getByTestId('roam-next')).toBeDisabled();
  await expect(page.getByTestId('roam-focus-header')).toBeVisible();
  await page.getByTestId('roam-focus-exit').click();
  await page.getByTestId('roam-order').click();
  await page.getByRole('option', { name: /Random|随机/ }).click();
  await expect(page).toHaveURL((url) => scoped(url) && url.searchParams.get('order') === 'random');
  await page.reload();
  await expect(question).toHaveText('Included');
  await expect(page.getByTestId('roam-next')).toBeDisabled();

  const filters = page.getByTestId('roam-tags');
  await filters.click({ timeout: 4000 });
  const picker = page.getByTestId('roam-tags-dialog');
  await expect(picker.getByRole('checkbox', { name: 'chosen', exact: true })).toBeChecked();
  await picker.getByTestId('roam-tags-clear').click();
  await picker.getByTestId('roam-tags-apply').click();
  await expect(page).toHaveURL((url) => !url.searchParams.has('tag') && url.searchParams.get('order') === 'random');
  await expect(page.getByTestId('roam-next')).toBeEnabled();

  await filters.click();
  await picker.getByRole('checkbox', { name: 'chosen-extra', exact: true }).click();
  await picker.getByTestId('roam-tags-apply').click();
  await expect(page).toHaveURL((url) => url.searchParams.get('tag') === 'chosen-extra');
  await expect(question).toHaveText('Excluded');
  await expect(page.getByTestId('roam-next')).toBeDisabled();
});

test('nested tags work in the card list, study, roam and note autocomplete', async ({ page }) => {
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Tag hierarchy' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/decks/${id}`;
  const endpoint = `/api/v1${path}`;
  const type = await api(page, 'POST', `${endpoint}/note-types`, { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const { id: noteType } = type.json as { id: string };
  const root = 'InnoDB';
  const parent = 'InnoDB::Pages';
  const leaf = 'InnoDB::Pages::Directory';
  const sibling = 'InnoDB::Pages::Chain';
  const fixture = await api(page, 'POST', `${endpoint}/notes`, {
    notes: [
      { note_type: noteType, fields: { front: 'Nested card', back: 'Answer' }, tags: [leaf, sibling, 'legacy'] },
      { note_type: noteType, fields: { front: 'Other card', back: 'Answer' }, tags: ['InnoDB::PagesExtra'] },
    ],
  });
  expect(fixture.json).toMatchObject({ created: 2 });
  await page.goto(path);
  await page.getByTestId('deck-tag-list-open').click();
  const select = page.getByTestId('deck-tag-list-dialog');
  const expand = (tag: string) => select.getByRole('button', { name: new RegExp(`^(Expand|展开) ${tag}$`) });
  await expect(select.getByRole('checkbox', { name: parent, exact: true })).toBeHidden();
  await expand(root).click();
  const parentLabel = select.getByRole('checkbox', { name: parent, exact: true }).locator('xpath=ancestor::label');
  await expect(parentLabel).toContainText(/1 note|1 条笔记/);
  await expand(parent).click();
  await expect(select.getByRole('checkbox', { name: leaf, exact: true })).toBeVisible();
  await select.getByRole('checkbox', { name: parent, exact: true }).click();
  await page.getByTestId('deck-tag-list-apply').click();
  await expect(page).toHaveURL((url) => url.searchParams.get('tag') === parent);
  await expect(page.getByText('Nested card', { exact: true })).toBeVisible();
  await expect(page.getByText('Other card', { exact: true })).toBeHidden();

  await page.getByTestId('deck-study-menu').click();
  await page.getByTestId('deck-tag-review-open').click();
  const study = page.getByTestId('deck-tag-review-dialog');
  await study.getByRole('button', { name: /^(Expand|展开) InnoDB$/ }).click();
  await study.getByRole('checkbox', { name: parent, exact: true }).click();
  await study.getByTestId('deck-tag-review-start').click();
  await expect(page).toHaveURL((url) => url.pathname === '/review' && url.searchParams.get('tag') === parent);
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Nested card');

  await page.goto(`/roam?deck=${id}&focus=0`);
  await page.getByTestId('roam-tags').click();
  const roam = page.getByTestId('roam-tags-dialog');
  await roam.getByRole('button', { name: /^(Expand|展开) InnoDB$/ }).click();
  await roam.getByRole('checkbox', { name: parent, exact: true }).click();
  await roam.getByTestId('roam-tags-apply').click();
  await expect(page).toHaveURL((url) => url.pathname === '/roam' && url.searchParams.get('tag') === parent);
  await expect(page.frameLocator('iframe[data-side="question"]:visible').locator('#qa')).toHaveText('Nested card');
  await expect(page.getByTestId('roam-next')).toBeDisabled();

  await page.goto(`${path}/notes/new`);
  const editor = page.getByTestId('note-tags-editor');
  await editor.fill('legacy, Direc');
  await expect(page.getByRole('option', { name: 'InnoDB › Pages › Directory' })).toBeVisible();
  await editor.press('ArrowDown');
  await editor.press('Enter');
  await expect(editor).toHaveValue(`legacy, ${leaf}`);
  await expect(page.getByRole('listbox')).toBeHidden();
  // Completion replaces the current tag only, even when it is not the last tag.
  await editor.fill('Chai, legacy');
  for (let i = 0; i < 10; i++) await editor.press('ArrowLeft');
  await expect(page.getByRole('option', { name: 'InnoDB › Pages › Chain' })).toBeVisible();
  await page.getByRole('option', { name: 'InnoDB › Pages › Chain' }).click();
  await expect(editor).toHaveValue(`${sibling}, legacy`);
  const richFields = page.frameLocator('iframe[src^="/edit-frame/"]');
  await richFields.nth(0).locator('#editor .ProseMirror').fill('New hierarchy card');
  await richFields.nth(1).locator('#editor .ProseMirror').fill('New answer');
  await page.getByTestId('note-submit').click();
  await expect(page).toHaveURL((url) => url.pathname === path);
  const saved = (await api(page, 'GET', `${endpoint}/notes`)).json as { notes: Array<{ fields: { front: string }; tags: string[] }> };
  expect(saved.notes.find((note) => note.fields.front.includes('New hierarchy card'))?.tags).toEqual([sibling, 'legacy']);
  expect(saved.notes.find((note) => note.fields.front === 'Nested card')?.tags).toEqual([leaf, sibling, 'legacy']);
});

test('dragging reorders sibling tags only and shares the saved order across pickers in one deck', async ({ page }) => {
  await signIn(page);
  const first = 'Topic::Pages::A';
  const second = 'Topic::Pages::B';
  const third = 'Topic::Pages::C';
  const other = 'Topic::Rows::Other';

  async function deckWithTags(name: string) {
    const deck = await api(page, 'POST', '/api/v1/decks', { name });
    expect(deck.status).toBe(201);
    const { id } = deck.json as { id: string };
    const path = `/decks/${id}`;
    const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
    expect(type.status).toBe(201);
    const note = await api(page, 'POST', `/api/v1${path}/notes`, { notes: [{
      note_type: (type.json as { id: string }).id,
      fields: { front: name, back: 'Answer' },
      tags: [first, second, third, other],
    }] });
    expect(note.json).toMatchObject({ created: 1 });
    return { id, path };
  }

  const main = await deckWithTags('Reordered tags');
  const isolated = await deckWithTags('Separate tag order');
  await page.goto(main.path);
  const list = page.getByTestId('deck-tag-list-dialog');

  async function openBranches(dialog: typeof list) {
    for (const path of ['Topic', 'Topic::Pages', 'Topic::Rows']) {
      await dialog.getByRole('button', { name: new RegExp(`^(Expand|展开) ${path}$`) }).click();
    }
  }

  const rows = (dialog: typeof list) => dialog.locator('[data-tag-row^="Topic::Pages::"]');
  const row = (path: string) => list.locator(`[data-tag-row="${path}"]`);
  const handle = (path: string) => row(path).locator('button[draggable="true"]');
  async function expectOrder(dialog: typeof list, order: string[]) {
    await expect.poll(() => rows(dialog).evaluateAll((nodes) => nodes.map((node) => node.getAttribute('data-tag-row')))).toEqual(order);
  }

  await page.getByTestId('deck-tag-list-open').click();
  await openBranches(list);
  await expectOrder(list, [first, second, third]);
  await handle(third).dragTo(row(first), { targetPosition: { x: 70, y: 3 } });
  await expectOrder(list, [third, first, second]);
  await handle(first).dragTo(row(other), { targetPosition: { x: 70, y: 3 } });
  await expectOrder(list, [third, first, second]);
  await expect(row(other)).toBeVisible();
  await handle(second).press('ArrowUp');
  await expectOrder(list, [third, second, first]);

  const saved = await api(page, 'GET', '/api/v1' + main.path + '/tag-order');
  expect(saved.status).toBe(200);
  expect(saved.json).toMatchObject({ tags: [third, second, first], version: 2 });
  await page.keyboard.press('Escape');
  await page.evaluate(() => {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith('engram:tag-order:v1:')) localStorage.removeItem(key);
    }
  });
  await page.reload();
  await page.getByTestId('deck-tag-list-open').click();
  await openBranches(list);
  await expectOrder(list, [third, second, first]);
  await page.keyboard.press('Escape');

  await page.getByTestId('deck-study-menu').click();
  await page.getByTestId('deck-tag-review-open').click();
  const study = page.getByTestId('deck-tag-review-dialog');
  await openBranches(study);
  await expectOrder(study, [third, second, first]);

  await page.goto(`/roam?deck=${main.id}&focus=0`);
  await page.getByTestId('roam-tags').click();
  const roam = page.getByTestId('roam-tags-dialog');
  await openBranches(roam);
  await expectOrder(roam, [third, second, first]);

  await page.goto(isolated.path);
  await page.getByTestId('deck-tag-list-open').click();
  await openBranches(list);
  await expectOrder(list, [first, second, third]);
});

test('unranked tags go oldest first and new tags follow the saved sibling order', async ({ page }) => {
  await signIn(page);
  const created = await api(page, 'POST', '/api/v1/decks', { name: 'Chronological tags' });
  expect(created.status).toBe(201);
  const path = '/decks/' + (created.json as { id: string }).id;
  const endpoint = '/api/v1' + path;
  const type = await api(page, 'POST', endpoint + '/note-types', { stock_id: 'engram:basic' });
  expect(type.status).toBe(201);
  const note_type = (type.json as { id: string }).id;
  const addTags = (labels: string[]) => api(page, 'POST', endpoint + '/notes', {
    notes: labels.map((tag) => ({ note_type, fields: { front: tag, back: 'Answer' }, tags: [tag] })),
  });
  expect((await addTags(['Topic::Zulu', 'Topic::Alpha'])).json).toMatchObject({ created: 2 });
  await page.goto(path + '/qa');
  const qa = page.getByTestId('deck-qa');
  await expect(qa.getByTestId('qa-item').locator('button')).toHaveText(['Q: Topic::Zulu', 'Q: Topic::Alpha']);

  await page.goto(path);
  const open = page.getByTestId('deck-tag-list-open');
  const dialog = page.getByTestId('deck-tag-list-dialog');
  const children = dialog.locator('[data-tag-row^="Topic::"]');
  const expand = async () => {
    await open.click();
    await dialog.getByRole('button', { name: /^(Expand|展开) Topic$/ }).click();
  };
  await expand();
  await expect(children).toHaveText([/Zulu/, /Alpha/]);
  await children.last().locator('button[draggable]').press('ArrowUp');
  await expect(children).toHaveText([/Alpha/, /Zulu/]);
  await page.keyboard.press('Escape');
  expect((await addTags(['Topic::Aardvark'])).json).toMatchObject({ created: 1 });
  await expand();
  await expect(children).toHaveText([/Alpha/, /Zulu/, /Aardvark/]);
});
