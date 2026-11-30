import { type APIRequestContext, expect } from '@playwright/test'

/** Matches a command in e2e/heimdall.e2e.yaml that finishes at once. */
export const PING_CRITERIA = ['type:ping']
/** Matches the `sleep 600` command in e2e/heimdall.e2e.yaml, so the job stays cancelable. */
export const SLEEP_CRITERIA = ['type:sleep']

export const PING_COMMAND_ID = 'ping-0.0.1'
export const LOCALHOST_CLUSTER_ID = 'localhost-0.0.1'

export type SubmittedJob = { id: string; name: string; status: string }

/** A name that no other test or earlier run uses, so the jobs list filter finds one row. */
export const uniqueJobName = (prefix: string): string =>
  `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`

export const submitJob = async (
  request: APIRequestContext,
  name: string,
  commandCriteria: string[],
): Promise<SubmittedJob> => {
  const response = await request.post('/api/v1/job', {
    data: {
      name,
      version: '0.0.1',
      context: {},
      command_criteria: commandCriteria,
      cluster_criteria: ['type:localhost'],
    },
  })
  expect(response.ok(), await response.text()).toBe(true)
  const job = (await response.json()) as SubmittedJob
  expect(job.id).toBeTruthy()
  return job
}

export const getJobStatus = async (
  request: APIRequestContext,
  id: string,
): Promise<string> => {
  const response = await request.get(`/api/v1/job/${id}`)
  expect(response.ok()).toBe(true)
  return ((await response.json()) as SubmittedJob).status
}

/** Waits until the worker pool picks the job up, so the UI shows a stable status. */
export const waitForJobStatus = async (
  request: APIRequestContext,
  id: string,
  statuses: string[],
): Promise<void> => {
  await expect
    .poll(() => getJobStatus(request, id), { timeout: 30_000 })
    .toMatch(new RegExp(`^(${statuses.join('|')})$`))
}

/** Best effort: stops a long-running job when a test fails before it cancels the job. */
export const cancelJobQuietly = async (
  request: APIRequestContext,
  id: string,
): Promise<void> => {
  await request.post(`/api/v1/job/${id}/cancel`).catch(() => undefined)
}
