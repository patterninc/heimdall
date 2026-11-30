import { expect, test } from '@playwright/test'

import {
  LOCALHOST_CLUSTER_ID,
  PING_COMMAND_ID,
  PING_CRITERIA,
  type SubmittedJob,
  submitJob,
  uniqueJobName,
  waitForJobStatus,
} from './support/api'
import {
  FROZEN_JOB_ID,
  freezeApiResponses,
  waitForStablePage,
} from './support/stable'

// Visual regression for the six list and detail pages. The pages call the real API; the browser
// then rewrites timestamps and generated values (see freezeApiResponses), so only a change in the
// UI or in @patterninc/pattern-ui changes the pixels. Update the baselines with
// `pnpm e2e:update-screenshots` and review the PNG diff before you commit.

const FROZEN_JOB_NAME = 'e2e-visual-job'

test.describe('Visual regression', () => {
  // The app scrolls inside its shell, not the document, so `fullPage` adds nothing. A taller fixed
  // viewport shows every section of the detail pages.
  test.use({ viewport: { width: 1440, height: 1280 } })

  test.describe('jobs', () => {
    let job: SubmittedJob
    let name: string

    test.beforeAll(async ({ request }) => {
      name = uniqueJobName('e2e-visual')
      job = await submitJob(request, name, PING_CRITERIA)
      await waitForJobStatus(request, job.id, ['SUCCEEDED'])
    })

    test.beforeEach(async ({ page }) => {
      await freezeApiResponses(page, {
        [job.id]: FROZEN_JOB_ID,
        [name]: FROZEN_JOB_NAME,
      })
    })

    test('jobs list', async ({ page }) => {
      // Other specs add jobs at the same time, so show only the job that this spec owns.
      await page.goto(`/jobs?name=${encodeURIComponent(name)}`)
      await expect(page.getByTestId(`job-row-${FROZEN_JOB_ID}`)).toBeVisible()
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('jobs-list.png')
    })

    test('job details', async ({ page }) => {
      await page.goto(`/jobs/${job.id}`)
      await expect(page.getByTestId('job-details-status')).toHaveText(
        'SUCCEEDED',
      )
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('job-details.png', {
        // The header subtitle shows the job ID from the URL, which the API rewrite cannot change.
        mask: [page.getByTestId('job-details-header').getByText(job.id)],
      })
    })
  })

  test.describe('commands and clusters', () => {
    test.beforeEach(async ({ page }) => {
      await freezeApiResponses(page)
    })

    test('commands list', async ({ page }) => {
      await page.goto('/commands')
      await expect(
        page.getByTestId(`command-row-${PING_COMMAND_ID}`),
      ).toBeVisible()
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('commands-list.png')
    })

    test('command details', async ({ page }) => {
      await page.goto(`/commands/${PING_COMMAND_ID}`)
      await expect(page.getByTestId('command-details-status')).toBeVisible()
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('command-details.png')
    })

    test('clusters list', async ({ page }) => {
      await page.goto('/clusters')
      await expect(
        page.getByTestId(`cluster-row-${LOCALHOST_CLUSTER_ID}`),
      ).toBeVisible()
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('clusters-list.png')
    })

    test('cluster details', async ({ page }) => {
      await page.goto(`/clusters/${LOCALHOST_CLUSTER_ID}`)
      await expect(page.getByTestId('cluster-details-status')).toBeVisible()
      await waitForStablePage(page)
      await expect(page).toHaveScreenshot('cluster-details.png')
    })
  })
})
