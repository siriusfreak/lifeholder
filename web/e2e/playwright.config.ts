import { defineConfig, devices } from '@playwright/test'

// E2E against a running instance: E2E_BASE=http://localhost:5173 npx playwright test -c e2e
// (make run-dev, or a deployed build behind DEV_AUTH_USER). Specs skip themselves without E2E_BASE.
export default defineConfig({
  testDir: '.',
  // The specs read the Russian UI: the signed-in members store ru first (e2e/storedLocale.ts).
  globalSetup: './global-setup.ts',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? 'github' : 'list',
  use: {
    baseURL: process.env.E2E_BASE ?? 'http://localhost:5173',
    testIdAttribute: 'data-testid',
    trace: 'retain-on-failure',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
})
