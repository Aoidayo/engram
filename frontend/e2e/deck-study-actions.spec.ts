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
