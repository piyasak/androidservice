import { expect, test } from '@playwright/test'
import { login } from './helpers'

const name = `e2e-${Date.now().toString(36)}`

test.describe.serial('operator journey on the synthetic demo tenant', () => {
  test('login shows the demo banner and overview', async ({ page }) => {
    await login(page, 'admin@demo.local')
    await expect(page.getByText('Demo tenant with synthetic data')).toBeVisible()
    await expect(page.getByText('Workers online')).toBeVisible()
  })

  test('create a mock device, see it run, install the synthetic app', async ({ page }) => {
    await login(page, 'admin@demo.local')
    await page.getByRole('link', { name: 'Devices' }).first().click()
    await page.getByRole('button', { name: 'Create device' }).click()
    const dialog = page.getByRole('dialog', { name: 'Create device' })
    await dialog.getByLabel('Name').fill(name)
    await dialog.getByLabel('Labels').fill('suite=e2e')
    await dialog.getByRole('button', { name: 'Create' }).click()
    await expect(page.getByRole('heading', { name })).toBeVisible()
    await expect(page.getByText('Mock', { exact: true }).first()).toBeVisible()
    await expect(page.locator('span', { hasText: /^running$/ }).first()).toBeVisible({ timeout: 20_000 })

    await page.getByRole('tab', { name: 'Apps' }).click()
    await page.getByLabel('App').selectOption({ label: 'com.droidfleet.synthetic 1.0.0 (built-in, mock only)' })
    await page.getByRole('button', { name: 'Install' }).click()
    await expect(page.getByRole('cell', { name: 'com.droidfleet.synthetic' })).toBeVisible()
    await expect(page.locator('td span', { hasText: /^installed$/ })).toBeVisible({ timeout: 20_000 })
  })

  test('live view streams frames and control taps the device', async ({ page }) => {
    await login(page, 'operator@demo.local')
    await page.goto('/devices')
    await page.getByRole('link', { name }).click()
    await page.getByRole('tab', { name: 'Live' }).click()
    await page.getByRole('button', { name: 'Take control' }).click()
    const screen = page.getByAltText('Live device screen')
    await expect(screen).toBeVisible()
    await expect(page.getByText(/live · control/)).toBeVisible()
    await page.getByRole('button', { name: 'home', exact: true }).click()
    await page.screenshot({ path: 'test-results/live-control.png' })
  })

  test('run the seeded workflow from the studio and watch it succeed', async ({ page }) => {
    await login(page, 'operator@demo.local')
    await page.goto('/workflows')
    await page.getByRole('link', { name: 'Synthetic login and add items' }).click()
    await expect(page.locator('.vue-flow__node').first()).toBeVisible()
    expect(await page.locator('.vue-flow__node').count()).toBeGreaterThan(10)
    await page.getByRole('button', { name: 'Validate' }).click()
    await expect(page.getByText('Workflow is valid')).toBeVisible()
    await page.screenshot({ path: 'test-results/studio.png' })
    await page.getByRole('button', { name: 'Run…' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByRole('radio', { name: 'Match labels' }).check()
    await dialog.getByLabel('Labels (all must match)').fill('suite=e2e')
    await dialog.getByRole('button', { name: 'Start run' }).click()
    await expect(page).toHaveURL(/\/runs\//)
    await expect(page.locator('span', { hasText: /^succeeded$/ }).first()).toBeVisible({ timeout: 40_000 })
    await expect(page.getByAltText(/Screenshot at step/)).toBeVisible()
    await page.screenshot({ path: 'test-results/run.png', fullPage: true })
  })

  test('viewer sees read-only controls', async ({ page }) => {
    await login(page, 'viewer@demo.local')
    await page.goto('/devices')
    await expect(page.getByRole('button', { name: 'Create device' })).toHaveCount(0)
    await page.getByRole('link', { name }).click()
    await expect(page.getByRole('button', { name: 'Delete' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Start' })).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'Audit log' })).toHaveCount(0)
  })

  test('admin deletes the device with typed confirmation', async ({ page }) => {
    await login(page, 'admin@demo.local')
    await page.goto('/devices')
    await page.getByRole('link', { name }).click()
    await page.getByRole('button', { name: 'Stop' }).click()
    await expect(page.locator('span', { hasText: /^stopped$/ }).first()).toBeVisible({ timeout: 20_000 })
    await page.getByRole('button', { name: 'Delete' }).click()
    const dialog = page.getByRole('dialog', { name: 'Delete device' })
    await expect(dialog.getByRole('button', { name: 'Delete device' })).toBeDisabled()
    await dialog.getByRole('textbox').fill(name)
    await dialog.getByRole('button', { name: 'Delete device' }).click()
    await expect(page).toHaveURL(/\/devices$/)
  })

  test('audit log records the session', async ({ page }) => {
    await login(page, 'auditor@demo.local')
    await page.goto('/audit')
    await expect(page.getByRole('cell', { name: 'device.create' }).first()).toBeVisible()
  })
})
