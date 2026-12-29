import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// Vitest stubs CSS imports (even ?raw), so the stylesheet is read from disk (vitest runs in web/; a
// `new URL(…, import.meta.url)` of a stylesheet the app imports is rewritten to a served path).
const calmCss = readFileSync('src/app/calm.css', 'utf8')

describe('privacy mode stylesheet', () => {
  // §9.63 × §9.65: a comment is free text («Что это за 45,90 €?»), blurred whole like letters.
  it('blurs comment bodies', () => {
    const rule = calmCss.slice(calmCss.indexOf(':is('), calmCss.indexOf('filter: blur(5px)'))
    expect(rule).toContain('.cmt-body')
  })
})
