import { describe, expect, it } from 'vitest'
import './testing.ts'
import { translate } from './messages.ts'

describe('the unit tests’ locale files', () => {
  it('are read as their dictionary registers, before anything renders', async () => {
    // A page or sheet a test imports on the way: its texts are there the moment it is.
    const { greetingMessages } = await import('./testdata/greeting.ts')
    expect(translate(greetingMessages, 'ru', 'hello', { name: 'Вера' })).toBe('Привет, Вера')
    expect(greetingMessages.ru.bye).toBe('Пока')
  })
})
