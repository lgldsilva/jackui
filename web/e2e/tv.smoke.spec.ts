import { test, expect } from '@playwright/test'

// TV mode smoke (#202) on the public /login screen, so it needs no seeded
// account: ?tv=1 turns the mode on, the remote's arrows walk the form by layout
// (out of a text field, too) with the TV-sized focus ring, and the choice persists.

test('TV mode: ?tv=1 enables D-pad navigation on /login', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', e => errors.push(e.message))
  await page.goto('/login?tv=1')
  await expect(page.locator('html')).toHaveClass(/\btv-mode\b/)

  const user = page.locator('#login-username')
  await expect(user).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(page.locator('#login-password')).toBeFocused()
  // Left/Right stay with the caret inside the field.
  await page.keyboard.press('ArrowRight')
  await expect(page.locator('#login-password')).toBeFocused()

  // Walk down to the footer (the disabled Sign in is skipped), then sideways;
  // the focus ring must be the TV-sized one.
  const create = page.getByRole('button', { name: /create account/i })
  for (let i = 0; i < 8 && !(await create.evaluate(el => el === document.activeElement)); i++) {
    await page.keyboard.press('ArrowDown')
  }
  await expect(create).toBeFocused()
  expect(await create.evaluate(el => getComputedStyle(el).outlineWidth)).toBe('4px')
  await page.keyboard.press('ArrowRight')
  await expect(page.getByRole('button', { name: /forgot password/i })).toBeFocused()
  // Up leaves the footer row (Google/passkey buttons depend on server config).
  const forgot = page.getByRole('button', { name: /forgot password/i })
  await page.keyboard.press('ArrowUp')
  await expect(forgot).not.toBeFocused()
  await expect(create).not.toBeFocused()

  // The choice persists: a reload without ?tv keeps TV mode on.
  await page.goto('/login')
  await expect(page.locator('html')).toHaveClass(/\btv-mode\b/)
  await page.goto('/login?tv=0')
  await expect(page.locator('html')).not.toHaveClass(/\btv-mode\b/)
  expect(errors).toEqual([])
})
