import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// Storybook is a development tool: the production build (npm run build, the Dockerfile) type-checks
// tsconfig.build.json, which leaves the stories and the Storybook setup out, and no file it checks
// may import Storybook, or a story's type error would fail an image build. Vitest runs in web/.
const pkg = JSON.parse(readFileSync('package.json', 'utf8')) as { scripts: Record<string, string> }
const build = readFileSync('tsconfig.build.json', 'utf8')

describe('the production build leaves Storybook out', () => {
  it('type-checks tsconfig.build.json, which excludes the stories', () => {
    expect(pkg.scripts.build).toMatch(/tsc --noEmit -p tsconfig\.build\.json/)
    expect(build).toContain('"src/**/*.stories.tsx"')
    expect(build).not.toMatch(/"\.storybook"|vitest\.config/)
  })

  it('checks no file that imports Storybook', () => {
    const excluded = new Set(['src/ui/kit/showcase/modes.ts'])
    const importing = readdirSync('src', { recursive: true, encoding: 'utf8' })
      .map((f) => join('src', f))
      .filter((f) => /\.tsx?$/.test(f) && !f.endsWith('.stories.tsx') && !excluded.has(f))
      .filter((f) => /from '(@storybook\/|storybook\/)/.test(readFileSync(f, 'utf8')))
    expect(importing).toEqual([])
  })
})
