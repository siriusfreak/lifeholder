import { describe, expect, it } from 'vitest'
import { wordDiff } from './wordDiff.ts'

describe('wordDiff', () => {
  it('marks the removed and the added words', () => {
    expect(wordDiff('Bäckerei — Lebensmittel.', 'Bäckerei — Essen gehen.')).toEqual([
      { op: 'same', text: 'Bäckerei — ' },
      { op: 'del', text: 'Lebensmittel.' },
      { op: 'ins', text: 'Essen gehen.' },
    ])
  })
  it('handles an empty side', () => {
    expect(wordDiff('', 'neu')).toEqual([{ op: 'ins', text: 'neu' }])
    expect(wordDiff('alt', '')).toEqual([{ op: 'del', text: 'alt' }])
    expect(wordDiff('gleich', 'gleich')).toEqual([{ op: 'same', text: 'gleich' }])
  })
})
