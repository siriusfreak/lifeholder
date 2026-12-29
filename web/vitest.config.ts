import { storybookTest } from '@storybook/addon-vitest/vitest-plugin'
import { playwright } from '@vitest/browser-playwright'
import { defineConfig, mergeConfig } from 'vitest/config'
import viteConfig from './vite.config.ts'

// Two projects (docs/development.md «Tests»): `unit`, the jsdom tests under src, and `storybook`,
// every story of .storybook/ rendered in headless Chromium, with its play function and the a11y
// addon's axe check. The Storybook plugin lives here, not in vite.config.ts, so the production
// build never loads it.
export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      projects: [
        {
          extends: true,
          test: {
            name: 'unit',
            environment: 'jsdom',
            setupFiles: ['./src/test/setup.ts'],
            include: ['src/**/*.test.{ts,tsx}'],
            restoreMocks: true,
            // Several 5 s findBy/waitFor bounds (src/test/setup.ts) must fit inside one test.
            testTimeout: 20_000,
            // renderApp.tsx preloads every lazy page in beforeAll; under load that import can
            // outlast the 10 s default hook bound the same way a first render outlasted the 1 s
            // findBy default.
            hookTimeout: 30_000,
            css: false,
          },
        },
        {
          extends: true,
          plugins: [storybookTest({ configDir: '.storybook' })],
          test: {
            name: 'storybook',
            browser: {
              enabled: true,
              headless: true,
              provider: playwright(),
              instances: [{ browser: 'chromium' }],
            },
          },
        },
      ],
    },
  }),
)
