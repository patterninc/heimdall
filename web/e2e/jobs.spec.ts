import { expect, test } from '@playwright/test'

import {
  PING_CRITERIA,
  SLEEP_CRITERIA,
  cancelJobQuietly,
  getJobStatus,
  submitJob,
  uniqueJobName,
  waitForJobStatus,
} from './support/api'

test.describe('Jobs', () => {
  test('a submitted job shows in the jobs list and opens its details page', async ({
    page,
    request,
  }) => {
    const name = uniqueJobName('e2e-ping')
    const job = await submitJob(request, name, PING_CRITERIA)
    await waitForJobStatus(request, job.id, ['SUCCEEDED'])

    await page.goto(`/jobs?name=${encodeURIComponent(name)}`)

    const row = page.getByTestId(`job-row-${job.id}`)
    await expect(row).toBeVisible()
    await expect(row).toContainText(name)
    await expect(row).toContainText('e2e-user')
    await expect(row).toContainText('ping-0.0.1')
    await expect(row).toContainText('SUCCEEDED')
    await expect(page.getByTestId('jobs-page-header')).toContainText(
      '1 results',
    )

    await page.getByTestId(`job-view-${job.id}`).click()

    await expect(page).toHaveURL(`/jobs/${job.id}`)
    const header = page.getByTestId('job-details-header')
    await expect(header).toContainText(name)
    await expect(header).toContainText(job.id)
    await expect(page.getByTestId('job-details-status')).toHaveText('SUCCEEDED')

    const overview = page.getByTestId('job-details-overview')
    await expect(overview).toContainText(job.id)
    await expect(overview).toContainText('e2e-user')
    await expect(overview).toContainText('Async')
    await expect(
      overview.getByRole('link', { name: 'ping-0.0.1' }),
    ).toHaveAttribute('href', '/commands/ping-0.0.1')
    await expect(
      overview.getByRole('link', { name: 'localhost-0.0.1' }),
    ).toHaveAttribute('href', '/clusters/localhost-0.0.1')
    await expect(
      page.getByTestId('job-details-command-criteria'),
    ).toContainText('type:ping')

    await expect(page.getByTestId('job-details-cancel')).toBeDisabled()

    await page.getByTestId('job-details-back').click()
    await expect(page).toHaveURL(/\/jobs$/)
    await expect(page.getByTestId('jobs-table')).toBeVisible()
  })

  test('a running job can be canceled from its details page', async ({
    page,
    request,
  }) => {
    const name = uniqueJobName('e2e-sleep')
    const job = await submitJob(request, name, SLEEP_CRITERIA)

    try {
      await waitForJobStatus(request, job.id, ['RUNNING'])

      await page.goto(`/jobs?name=${encodeURIComponent(name)}`)
      const row = page.getByTestId(`job-row-${job.id}`)
      await expect(row).toContainText('RUNNING')
      await page.getByTestId(`job-view-${job.id}`).click()

      await expect(page).toHaveURL(`/jobs/${job.id}`)
      await expect(page.getByTestId('job-details-status')).toHaveText('RUNNING')

      const cancelButton = page.getByTestId('job-details-cancel')
      await expect(cancelButton).toBeEnabled()
      await cancelButton.click()

      const dialog = page.getByTestId('job-details-cancel-confirm')
      await expect(dialog).toContainText('Cancel job?')
      await expect(dialog).toContainText(name)
      await dialog.getByRole('button', { name: 'Cancel job' }).click()

      await expect(dialog).toBeHidden()
      await expect(page.getByText('Job is being canceled…')).toBeVisible()
      // The API sets CANCELING at once. The worker then stops the job, and the status can become
      // CANCELED before the details page fetches it again.
      await expect(page.getByTestId('job-details-status')).toHaveText(
        /^(CANCELING|CANCELED)$/,
      )
      await expect(
        page
          .getByTestId('job-details-overview')
          .getByText('Canceled by', { exact: true })
          .locator('xpath=following-sibling::dd[1]'),
      ).toHaveText('e2e-user')
      expect(await getJobStatus(request, job.id)).toMatch(
        /^(CANCELING|CANCELED)$/,
      )
    } finally {
      await cancelJobQuietly(request, job.id)
    }
  })
})
