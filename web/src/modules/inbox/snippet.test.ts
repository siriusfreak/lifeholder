import { describe, expect, it } from 'vitest'
import { cleanSnippet } from './snippet.ts'

describe('cleanSnippet', () => {
  it('keeps a «Text<url>» address apart from the text before it', () => {
    expect(
      cleanSnippet('Neues von Muster GmbH<https://c.gle/track?id=abc123&u=1234567890abcdef>'),
    ).toBe('Neues von Muster GmbH c.gle/…')
  })
})
