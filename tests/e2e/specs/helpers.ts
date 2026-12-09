import { expect, type Page } from '@playwright/test'

export const password = (): string => {
  const p = process.env.DEMO_PASSWORD
  if (!p) throw new Error('DEMO_PASSWORD must be set (see .env)')
  return p
}

export async function login(page: Page, email: string): Promise<void> {
  await page.goto('/login')
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Password').fill(password())
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
}
