import type { StorybookConfig } from '@storybook/react-vite'

// The kit showcase (docs/development.md «Storybook»): stories beside the kit components, built by
// Storybook's Vite builder on top of web/vite.config.ts, so the kit stylesheets, the CSS Modules
// with their typed class names and the React Aria locale trimming work as in the app. It is a
// development tool only: nothing under .storybook/ or *.stories.tsx is imported by the app, and
// `npm run build` neither bundles nor type-checks it (tsconfig.build.json).
const config: StorybookConfig = {
  framework: { name: '@storybook/react-vite', options: {} },
  stories: ['../src/**/*.stories.tsx'],
  addons: ['@storybook/addon-docs', '@storybook/addon-a11y', '@storybook/addon-vitest'],
  // The self-hosted fonts tokens.css loads from /fonts.
  staticDirs: [{ from: '../public/fonts', to: '/fonts' }],
  core: { disableTelemetry: true },
}

export default config
