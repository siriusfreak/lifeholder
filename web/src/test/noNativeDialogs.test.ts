import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// The browser's own confirm/alert/prompt block the page, ignore the theme and the language, and
// cannot be tested by role: questions go through the kit's ConfirmDialog (ui/kit/Dialog.tsx,
// useConfirm), news through its toast. Vitest runs in web/.
function sources(dir: string): string[] {
  return readdirSync(dir, { recursive: true, encoding: 'utf8' })
    .filter((f) => /\.tsx?$/.test(f) && !/\.(test|stories)\.tsx?$/.test(f))
    .map((f) => join(dir, f))
}

// window.confirm(…) and friends, and a bare alert(…)/prompt(…); a bare confirm(…) is useConfirm's.
const NATIVE = /window\.(?:confirm|alert|prompt)\(|(?<![\w.])(?:alert|prompt)\(/

describe('no native dialogs', () => {
  it('the pattern finds them', () => {
    expect(NATIVE.test('if (window.confirm(t(x))) go()')).toBe(true)
    expect(NATIVE.test('alert(message)')).toBe(true)
    expect(NATIVE.test('confirm({ title })')).toBe(false)
    expect(NATIVE.test('api.prompt(x)')).toBe(false)
  })

  it('src calls no window.confirm, alert or prompt', () => {
    const hits = sources('src').flatMap((f) =>
      readFileSync(f, 'utf8')
        .split('\n')
        .flatMap((line, i) =>
          NATIVE.test(line) && !/^\s*\/\//.test(line) ? [`${f}:${i + 1}: ${line.trim()}`] : [],
        ),
    )
    expect(hits).toEqual([])
  })
})
