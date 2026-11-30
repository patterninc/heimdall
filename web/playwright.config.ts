import { defineConfig, devices } from '@playwright/test'

// Where the Heimdall API listens. `pnpm e2e` sets it to the compose service; `pnpm e2e:local`
// uses the port that e2e/docker-compose.e2e.yaml publishes (E2E_API_PORT).
const apiUrl =
  process.env.E2E_API_URL ??
  `http://localhost:${process.env.E2E_API_PORT || 9190}`

// Set E2E_BASE_URL to test a UI that already runs (for example http://localhost:9190, the UI that
// the heimdall container serves). `pnpm e2e` sets it in the container from E2E_DOCKER_BASE_URL.
// When it is not set, Playwright builds this working tree and starts `next start` on port 4100,
// with its /api/v1 calls sent to apiUrl.
const externalBaseUrl = process.env.E2E_BASE_URL
const localPort = Number(process.env.E2E_PORT ?? 4100)
const baseURL = externalBaseUrl || `http://localhost:${localPort}`

// The baselines in e2e/__screenshots__ are made in the Playwright container (`pnpm e2e`), because
// fonts and anti-aliasing differ from one OS to another. Outside the container, the visual specs
// are skipped unless E2E_VISUAL=1.
const runVisual =
  process.env.E2E_IN_DOCKER === '1' || process.env.E2E_VISUAL === '1'

export default defineConfig({
  testDir: './e2e',
  testIgnore: runVisual ? [] : ['**/visual.spec.ts'],
  outputDir: './test-results',
  snapshotPathTemplate: '{testDir}/__screenshots__/{testFilePath}/{arg}{ext}',
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  // Every spec shares one Heimdall instance and its worker pool.
  workers: process.env.CI ? 2 : undefined,
  timeout: 60_000,
  expect: {
    timeout: 15_000,
    toHaveScreenshot: {
      animations: 'disabled',
      caret: 'hide',
      scale: 'css',
      // The baselines and the runs use the same container, so the pixels must match. The per-pixel
      // color threshold (0.2 by default) absorbs anti-aliasing noise.
      maxDiffPixels: 0,
    },
  },
  reporter: process.env.CI
    ? [['list'], ['html', { open: 'never' }], ['github']]
    : [['list'], ['html', { open: 'never' }]],
  use: {
    baseURL,
    // The API reads the user from this header (configs/local.yaml, `auth` section).
    extraHTTPHeaders: { 'X-Heimdall-User': 'e2e-user' },
    locale: 'en-US',
    timezoneId: 'UTC',
    colorScheme: 'light',
    reducedMotion: 'reduce',
    testIdAttribute: 'qa-test-id',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        viewport: { width: 1440, height: 900 },
        deviceScaleFactor: 1,
      },
    },
  ],
  webServer: externalBaseUrl
    ? undefined
    : {
        command: `pnpm build && pnpm exec next start --port ${localPort}`,
        url: baseURL,
        env: { API_URL: apiUrl },
        reuseExistingServer: !process.env.CI,
        timeout: 300_000,
        stdout: 'ignore',
        stderr: 'pipe',
      },
})
