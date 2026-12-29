import { describe, expect, it } from 'vitest'
import { ASK_MAX, askDraft } from './assistant.tsx'

describe('askDraft', () => {
  it('puts the words first, so they title the conversation, and the context last', () => {
    expect(
      askDraft('Почему так много?', [{ id: 'p', label: 'Деньги → Транзакции' }], 'Контекст'),
    ).toBe('Почему так много?\n\nКонтекст: Деньги → Транзакции')
    expect(askDraft('Привет', [], 'Контекст')).toBe('Привет')
  })

  it('keeps the context when the words are long', () => {
    const out = askDraft('я'.repeat(ASK_MAX), [{ id: 'p', label: 'Деньги' }], 'Контекст')
    expect(out).toHaveLength(ASK_MAX)
    expect(out.endsWith('\n\nКонтекст: Деньги')).toBe(true)
  })
})
