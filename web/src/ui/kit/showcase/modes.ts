// The light/dark/compact versions of a story: the same args, render and play, with the globals
// .storybook/preview.tsx reads fixed, so `npm run test:stories` (and the a11y check) runs each
// one in every mode, and the sidebar shows them side by side.

interface WithGlobals {
  name?: string
  globals?: Record<string, unknown>
}

export function inDark<S extends WithGlobals>(story: S, name = 'Dark'): S {
  return { ...story, name, globals: { ...story.globals, theme: 'dark' } }
}

export function inCompact<S extends WithGlobals>(story: S, name = 'Compact'): S {
  return { ...story, name, globals: { ...story.globals, density: 'compact' } }
}
