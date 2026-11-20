import { test, expect } from '@playwright/test';
import { api, signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('browses the parent deck alongside the editor without losing unsaved changes', async ({ page }) => {
  page.setDefaultTimeout(7000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await signIn(page);
  const deck = await api(page, 'POST', '/api/v1/decks', { name: 'Editor sidebar deck' });
  expect(deck.status).toBe(201);
  const { id } = deck.json as { id: string };
  const path = `/decks/${id}`;
  const type = await api(page, 'POST', `/api/v1${path}/note-types`, { stock_id: 'engram:basic' });
  const noteType = (type.json as { id: string }).id;
  const made = await api(page, 'POST', `/api/v1${path}/notes`, {
    notes: Array.from({ length: 52 }, (_, i) => ({
      note_type: noteType,
      tags: ['selected'],
      fields: { front: `<strong>Sidebar note ${i + 1}</strong>`, back: 'Answer' },
    })),
  });
  expect(made.json).toMatchObject({ created: 52 });

  await page.goto(`${path}?q=Sidebar&tag=selected&page=2`);
  const firstCard = page.getByRole('link', { name: 'Sidebar note 51', exact: true });
  await expect(firstCard).toBeVisible();
  let listRequests = 0;
  page.on('request', (request) => {
    if (request.method() === 'GET' && new URL(request.url()).pathname === `/api/v1${path}/notes`) listRequests++;
  });
  await firstCard.click();
  const sidebar = page.getByTestId('note-deck-sidebar');
  const toggle = page.getByTestId('note-deck-sidebar-toggle');
  const editor = page.getByTestId('note-editor-form');
  await expect(editor).toBeVisible();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(sidebar).toHaveCount(0);
  expect(listRequests).toBe(0);
  await toggle.click();
  await expect(sidebar.getByRole('link', { name: 'Editor sidebar deck' })).toBeVisible();
  await expect(sidebar.getByRole('link', { name: 'Sidebar note 51' })).toHaveAttribute('aria-current', 'page');
  await expect(sidebar.getByRole('link', { name: 'Sidebar note 52' })).toBeVisible();
  await expect(page.getByTestId('note-preview-panel')).toBeVisible();
  expect((await sidebar.boundingBox())!.x + (await sidebar.boundingBox())!.width).toBeLessThan((await editor.boundingBox())!.x);

  const source = page.getByTestId('note-source-url');
  await source.fill('https://example.com/example');
  const next = sidebar.getByRole('link', { name: 'Sidebar note 52' });
  await next.click();
  await expect(page.getByTestId('note-edit-leave-dialog')).toBeVisible();
  await page.getByTestId('note-edit-leave-cancel').click();
  await expect(source).toHaveValue('https://example.com/example');
  await next.click();
  await page.getByTestId('note-edit-leave-confirm').click();
  await expect(next).toHaveAttribute('aria-current', 'page');

  await sidebar.getByRole('button', { name: 'Previous' }).click();
  await sidebar.getByRole('link', { name: 'Sidebar note 1', exact: true }).click();
  await expect(sidebar.getByRole('link', { name: 'Sidebar note 1', exact: true })).toHaveAttribute('aria-current', 'page');

  await toggle.click();
  await expect(sidebar).toHaveCount(0);
  await toggle.click();
  await expect(sidebar).toBeVisible();
  await page.getByTestId('note-edit-back').click();
  await expect(page.getByRole('link', { name: 'Sidebar note 51', exact: true })).toBeVisible();
  const returned = new URL(page.url());
  expect(returned.searchParams.get('page')).toBe('2');
  expect(returned.searchParams.get('tag')).toBe('selected');

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('link', { name: 'Sidebar note 51', exact: true }).click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(sidebar).toHaveCount(0);
  await toggle.click();
  await expect(sidebar.getByRole('link', { name: 'Sidebar note 51' })).toHaveAttribute('aria-current', 'page');
});
