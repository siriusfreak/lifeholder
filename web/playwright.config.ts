import { defineConfig, devices } from '@playwright/test'

// E2E runs against a running server (make run-dev or a deployed instance); select by data-testid.
export default defineConfig({
  testDir: './e2e',
  // The specs read the Russian UI: the signed-in members store ru first (e2e/storedLocale.ts).
  globalSetup: './e2e/global-setup.ts',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? 'github' : 'list',
  use: {
    baseURL: process.env.BASE_URL ?? 'http://localhost:5173',
    testIdAttribute: 'data-testid',
    trace: 'retain-on-failure',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
})
