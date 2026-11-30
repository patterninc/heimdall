import { type Page, expect } from '@playwright/test'

/** 2025-01-01 00:00:00 UTC. Every timestamp in a frozen response gets this value. */
export const FROZEN_EPOCH = 1735689600

export const FROZEN_JOB_ID = '00000000-0000-4000-8000-000000000000'

type Json = null | boolean | number | string | Json[] | { [key: string]: Json }

const TIMESTAMP_KEYS = new Set(['created_at', 'updated_at'])

const freeze = (value: Json, replacements: Map<string, string>): Json => {
  if (Array.isArray(value))
    return value.map((item) => freeze(item, replacements))
  if (value && typeof value === 'object') {
    return Object.fromEntries(
      Object.entries(value).map(([key, item]) => [
        key,
        TIMESTAMP_KEYS.has(key) && typeof item === 'number'
          ? FROZEN_EPOCH
          : freeze(item, replacements),
      ]),
    )
  }
  if (typeof value === 'string') {
    let out = value
    for (const [from, to] of replacements) out = out.split(from).join(to)
    return out
  }
  return value
}

/**
 * Rewrites the API responses in the browser so the screenshots do not change from run to run:
 * every `created_at` / `updated_at` becomes FROZEN_EPOCH, and each value in `replacements`
 * (for example a generated job ID) is replaced everywhere it occurs. The API stays the real one.
 */
export const freezeApiResponses = async (
  page: Page,
  replacements: Record<string, string> = {},
): Promise<void> => {
  const map = new Map(Object.entries(replacements))
  await page.route('**/api/v1/**', async (route) => {
    const response = await route.fetch()
    const contentType = response.headers()['content-type'] ?? ''
    if (!contentType.includes('application/json')) {
      await route.fulfill({ response })
      return
    }
    const body = freeze((await response.json()) as Json, map)
    await route.fulfill({ response, json: body })
  })
}

/**
 * Waits until the page is ready for a screenshot: data loaded (no skeletons), web fonts loaded,
 * and no pending network calls.
 */
export const waitForStablePage = async (page: Page): Promise<void> => {
  await expect(page.locator('[data-slot="skeleton"]')).toHaveCount(0)
  await page.waitForLoadState('networkidle')
  await page.evaluate(() => document.fonts.ready)
}
