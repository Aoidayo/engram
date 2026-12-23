import { expect, test } from '@playwright/test';
import { signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL });

test('sidebar rows keep their height when the window gets shorter', async ({ page }) => {
  await page.setViewportSize({ width: 1200, height: 1100 });
  await signIn(page);
  await page.goto('/import');
  const scroll = page.getByTestId('app-sidebar-scroll');
  const settings = scroll.locator('a[href="/settings"]');
  await expect(settings).toBeVisible();
  const height = (await settings.boundingBox())!.height;
  await page.setViewportSize({ width: 1200, height: 600 });
  await expect.poll(() => scroll.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true);
  await expect.poll(async () => (await settings.boundingBox())!.height).toBe(height);
  await expect(scroll).toHaveCSS('scrollbar-width', 'none');
  await settings.scrollIntoViewIfNeeded();
  await expect(settings).toBeInViewport();
});
