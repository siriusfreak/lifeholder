import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

// Vitest stubs CSS imports, so the stylesheet is read from disk; jsdom does no layout, so this
// pins the rules that keep the page full width and the rows inside their table.
const css = readFileSync(resolve(import.meta.dirname, 'prices.css'), 'utf8').replace(
  /\/\*[\s\S]*?\*\//g,
  '',
)

describe('prices layout', () => {
  it('takes the full width of the content area', () => {
    const page = /\.price-page\s*\{([^}]*)\}/.exec(css)?.[1] ?? ''
    expect(page).not.toMatch(/max-width/)
    expect(page).toMatch(/width:\s*100%/)
  })

  it('lets the change chip wrap inside its cell', () => {
    const body = /\.price-cell-change \.chip\s*\{([^}]*)\}/.exec(css)?.[1] ?? ''
    expect(body).toMatch(/white-space:\s*normal/)
    expect(body).toMatch(/max-width:\s*100%/)
  })

  it('drops the header and stacks the cells on a phone', () => {
    const phone = css.slice(css.indexOf('@media (max-width: 720px)'))
    expect(phone).toMatch(/\.price-head\s*\{\s*display:\s*none/)
    expect(phone).toMatch(/"name name"\s*"shop last"\s*"change count"\s*"hist hist"/)
  })
})
