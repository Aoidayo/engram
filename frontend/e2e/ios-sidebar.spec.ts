import { expect, test } from '@playwright/test';
import { signIn } from './session';

test.use({ baseURL: process.env.ENGRAM_E2E_BASE_URL, viewport: { width: 390, height: 844 }, hasTouch: true });

test('iOS opens the narrow sidebar only on a rightward edge swipe', async ({ page }) => {
  await page.addInitScript(() => Object.assign(window, { __ENGRAM_IOS__: true }));
  await signIn(page);
  await page.goto('/decks');
  const trigger = page.getByTestId('sidebar-drawer-trigger');
  await expect(trigger).toBeVisible();
  const swipe = (x: number, dx: number, dy: number) => page.evaluate(({ x, dx, dy }) => {
    const target = document.querySelector('main')!;
    const touch = (clientX: number, clientY: number) => new Touch({ identifier: 1, target, clientX, clientY });
    target.dispatchEvent(new TouchEvent('touchstart', { bubbles: true, touches: [touch(x, 180)] }));
    target.dispatchEvent(new TouchEvent('touchmove', { bubbles: true, touches: [touch(x + dx, 180 + dy)] }));
    target.dispatchEvent(new TouchEvent('touchend', { bubbles: true, changedTouches: [touch(x + dx, 180 + dy)] }));
  }, { x, dx, dy });
  await swipe(12, 15, 110);
  await swipe(100, 100, 0);
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  await swipe(12, 100, 10);
  const drawer = page.getByRole('dialog');
  await expect(drawer).toBeVisible();
  await expect(page.getByTestId('sidebar-drawer-title')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
});
