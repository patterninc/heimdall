import { expect, test } from '@playwright/test'

import { PING_COMMAND_ID } from './support/api'

test.describe('Commands', () => {
  test('the list shows the configured commands and opens a command', async ({
    page,
  }) => {
    await page.goto('/commands')

    await expect(page.getByTestId('commands-page-header')).toContainText(
      'Commands',
    )
    const row = page.getByTestId(`command-row-${PING_COMMAND_ID}`)
    await expect(row).toBeVisible()
    await expect(row).toContainText('Test ping command')
    await expect(row).toContainText('ping')
    await expect(row).toContainText('ACTIVE')
    await expect(page.getByTestId('command-row-sleep-0.0.1')).toContainText(
      'shell',
    )

    await page.getByTestId(`command-view-${PING_COMMAND_ID}`).click()

    await expect(page).toHaveURL(`/commands/${PING_COMMAND_ID}`)
    await expect(page.getByTestId('command-details-header')).toContainText(
      PING_COMMAND_ID,
    )
    await expect(page.getByTestId('command-details-status')).toHaveText(
      'ACTIVE',
    )
    const overview = page.getByTestId('command-details-overview')
    await expect(overview).toContainText(PING_COMMAND_ID)
    await expect(overview).toContainText('ping')
    await expect(overview).toContainText('0.0.1')
    await expect(overview).toContainText('Test ping command')
    await expect(page.getByTestId('command-details-tags')).toContainText(
      'type:ping',
    )
    await expect(
      page.getByTestId('command-details-cluster-tags'),
    ).toContainText('type:localhost')
  })

  test('the name filter narrows the list', async ({ page }) => {
    await page.goto('/commands?name=sleep-0.0.1')

    await expect(page.getByTestId('command-row-sleep-0.0.1')).toBeVisible()
    await expect(
      page.getByTestId(`command-row-${PING_COMMAND_ID}`),
    ).toHaveCount(0)
    await expect(page.getByTestId('commands-page-header')).toContainText(
      '1 results',
    )
  })

  test('an unknown command shows the error state', async ({ page }) => {
    await page.goto('/commands/does-not-exist')

    await expect(page.getByTestId('command-details-error')).toContainText(
      "We couldn't load this command",
    )
  })
})
