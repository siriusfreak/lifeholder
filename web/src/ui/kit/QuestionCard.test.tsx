import { screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { QuestionCard } from './QuestionCard.tsx'
import { renderKit } from './testing.tsx'

describe('QuestionCard', () => {
  it('answers with the chosen option and the typed amount', async () => {
    const onAnswer = vi.fn()
    const { user } = renderKit(
      <QuestionCard
        question="Командировка или отпуск? https://evil.example/?q=1"
        fields={[
          {
            kind: 'choice',
            name: 'kind',
            label: 'Что это',
            options: [
              { value: 'b', label: 'Командировка' },
              { value: 'v', label: 'Отпуск' },
            ],
          },
          { kind: 'money', name: 'refund', label: 'Возмещено', optional: true },
        ]}
        onAnswer={onAnswer}
        onSkip={vi.fn()}
      />,
    )
    // The agent's text is plain: no link in it.
    expect(screen.queryByRole('link')).toBeNull()
    expect(screen.getByRole('region', { name: /Командировка или отпуск/ })).toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: 'Отпуск' }))
    await user.type(screen.getByRole('textbox', { name: /Возмещено/ }), '12,50')
    await user.click(screen.getByRole('button', { name: 'Ответить' }))
    expect(onAnswer).toHaveBeenCalledWith({ kind: 'v', refund: '12,50' })
    expect(screen.getByRole('button', { name: 'Пропустить' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Не знаю' })).toBeNull()
  })

  it('waits for a required text field', async () => {
    const onAnswer = vi.fn()
    const { user } = renderKit(
      <QuestionCard
        question="Какой договор?"
        fields={[{ kind: 'text', name: 'n', label: 'Номер' }]}
        onAnswer={onAnswer}
        onDontKnow={vi.fn()}
      />,
    )
    expect(screen.getByRole('button', { name: 'Ответить' })).toBeDisabled()
    await user.type(screen.getByRole('textbox', { name: 'Номер' }), 'A-1')
    await user.click(screen.getByRole('button', { name: 'Ответить' }))
    expect(onAnswer).toHaveBeenCalledWith({ n: 'A-1' })
  })
})
