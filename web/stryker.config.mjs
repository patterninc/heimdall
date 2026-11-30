/** @type {import('@stryker-mutator/api/core').PartialStrykerOptions} */
const config = {
  testRunner: 'vitest',
  plugins: ['@stryker-mutator/vitest-runner'],
  vitest: {
    configFile: 'vitest.config.mts',
  },
  mutate: [
    'src/common/**/*.{ts,tsx}',
    'src/modules/*/Helper.{ts,tsx}',
    '!src/**/*.test.{ts,tsx}',
  ],
  coverageAnalysis: 'perTest',
  // With more processes, the debounce-based integration tests time out in the initial test run.
  concurrency: 4,
  reporters: ['clear-text', 'progress', 'html', 'json'],
  htmlReporter: { fileName: 'reports/mutation/mutation.html' },
  jsonReporter: { fileName: 'reports/mutation/mutation.json' },
  thresholds: { high: 80, low: 60, break: null },
  tempDirName: '.stryker-tmp',
  cleanTempDir: 'always',
}

export default config
