import optimizeLocales from '@react-aria/optimize-locales-plugin'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import { patchCssModules } from 'vite-css-modules'

// The Go server owns /api (REST + SSE) and the Connect procedures (/lifeholder.<m>.v1.<Service>/…)
// on :8080 in dev; Vite only serves the SPA.
// `make run-dev` starts both. The production build goes to web/dist; the Dockerfile (or
// `make web-embed`) copies it into internal/web/dist for go:embed.
export default defineConfig({
  // Component styles are CSS Modules (Component.module.css beside the component, docs/development.md «Styles»).
  // vite-css-modules runs them through the same pipeline as the rest of the CSS and writes a typed
  // Component.module.css.d.ts beside each one (git-ignored; `npm run css-types` writes them before
  // tsc), so a class the stylesheet does not define is a type error.
  plugins: [
    react(),
    patchCssModules({ generateSourceTypes: true, exportMode: 'default' }),
    // React Aria ships strings for ~35 locales; keep the UI's two (i18n/format.ts INTL_LOCALE) and
    // German, the language of the household's documents. Most packages have no en-GB strings and
    // fall back to en-US: without it the English UI read undefined and every menu crashed its page.
    optimizeLocales.vite({ locales: ['ru-RU', 'en-GB', 'en-US', 'de-DE'] }),
  ],
  css: {
    modules: {
      localsConvention: 'camelCaseOnly',
    },
  },
  build: {
    // Vite 8's default target (chrome111 / safari16.4 / ios16.4) lets Lightning CSS write media and
    // container queries in range syntax, (width<=640px), which Safari/iOS 16.0-16.3 ignore, so
    // those phones would get the desktop layout. Keep Vite 7's baseline so the queries stay
    // (max-width:640px) and the JS syntax floor does not move either.
    target: ['chrome107', 'edge107', 'firefox104', 'safari16', 'ios16'],
    rolldownOptions: {
      // The share-target service worker (src/sw.ts, §9.59) is its own entry, emitted as /sw.js so
      // its scope is the whole app; it imports nothing, so it never shares a chunk with the page.
      input: { main: 'index.html', sw: 'src/sw.ts' },
      output: {
        entryFileNames: (chunk) => (chunk.name === 'sw' ? 'sw.js' : 'assets/[name]-[hash].js'),
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: false,
      },
      '/lifeholder.': {
        target: 'http://localhost:8080',
        changeOrigin: false,
      },
      // The app's own sign-in (AUTH_MODE=login, PUBLIC_ORIGIN http://localhost:5173).
      '/auth/': {
        target: 'http://localhost:8080',
        changeOrigin: false,
      },
    },
  },
})
