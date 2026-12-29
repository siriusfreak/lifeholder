import { describe, expect, it } from 'vitest'
import { genitiveRu } from './hideMessages.ts'

describe('genitiveRu', () => {
  it('puts a Russian first name in the genitive and leaves others alone', () => {
    expect(genitiveRu('Инга')).toBe('Инги')
    expect(genitiveRu('Анна')).toBe('Анны')
    expect(genitiveRu('Мария')).toBe('Марии')
    expect(genitiveRu('Андрей')).toBe('Андрея')
    expect(genitiveRu('Олег')).toBe('Олега')
    expect(genitiveRu('Игорь')).toBe('Игоря')
    expect(genitiveRu('Инга Петрова')).toBe('Инги')
    expect(genitiveRu('Inga')).toBe('Inga')
    expect(genitiveRu('inga@example.com')).toBe('inga@example.com')
  })
})
