import { expect, test } from '@playwright/test'

import { LOCALHOST_CLUSTER_ID } from './support/api'

test.describe('Clusters', () => {
  test('the list shows the configured cluster and opens it', async ({
    page,
  }) => {
    await page.goto('/clusters')

    await expect(page.getByTestId('clusters-page-header')).toContainText(
      'Clusters',
    )
    const row = page.getByTestId(`cluster-row-${LOCALHOST_CLUSTER_ID}`)
    await expect(row).toBeVisible()
    await expect(row).toContainText('0.0.1')
    await expect(row).toContainText('ACTIVE')

    await page.getByTestId(`cluster-view-${LOCALHOST_CLUSTER_ID}`).click()

    await expect(page).toHaveURL(`/clusters/${LOCALHOST_CLUSTER_ID}`)
    await expect(page.getByTestId('cluster-details-header')).toContainText(
      LOCALHOST_CLUSTER_ID,
    )
    await expect(page.getByTestId('cluster-details-status')).toHaveText(
      'ACTIVE',
    )
    const overview = page.getByTestId('cluster-details-overview')
    await expect(overview).toContainText(LOCALHOST_CLUSTER_ID)
    await expect(overview).toContainText('Just a localhost')
    await expect(page.getByTestId('cluster-details-tags')).toContainText(
      'type:localhost',
    )
    await expect(page.getByTestId('cluster-details-tags')).toContainText(
      'data:local',
    )

    await page.getByTestId('cluster-details-back').click()
    await expect(page).toHaveURL(/\/clusters$/)
  })

  test('an unknown cluster shows the error state', async ({ page }) => {
    await page.goto('/clusters/does-not-exist')

    await expect(page.getByTestId('cluster-details-error')).toContainText(
      "We couldn't load this cluster",
    )
  })
})
