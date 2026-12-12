import { defineConfig, devices } from '@playwright/test'

// The screen checks that run against a real server (e2e-live/), apart from e2e/, whose specs
// answer the API themselves. It starts no server: QA_BASE_URL names a running test server.
export default defineConfig({
  testDir: './e2e-live',
  outputDir: './test-results/live-artifacts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  timeout: 60000,
  // A test server answers its first page slowly; what is checked is the page, not its speed.
  expect: { timeout: 15000 },
  use: {
    baseURL: process.env.QA_BASE_URL,
    trace: 'retain-on-failure'
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }]
})
