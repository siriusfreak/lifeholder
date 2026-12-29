import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { ContextChip } from './ContextChip.tsx'
import { RevertReport } from './RevertReport.tsx'
import { ToolCallRow } from './ToolCallRow.tsx'
import { renderKit } from './testing.tsx'

describe('RevertReport', () => {
  it('says what was set back, what was left alone and why, and what cannot be undone', () => {
    renderKit(
      <RevertReport
        reverted={4}
        skipped={[
          { label: 'Spotify Family', reason: 'changed_since' },
          { label: 'X', reason: 'odd' },
        ]}
        notUndone={['уведомление']}
      />,
    )
    const list = screen.getByRole('list', { name: 'Что сделал откат' })
    expect(within(list).getByText('Возвращено: 4')).toBeInTheDocument()
    expect(within(list).getByText('Пропущено: 2')).toBeInTheDocument()
    expect(within(list).getByText('Spotify Family — изменена после')).toBeInTheDocument()
    expect(within(list).getByText('X — odd')).toBeInTheDocument()
    expect(within(list).getByText('Не откатывается: 1')).toBeInTheDocument()
    expect(within(list).getByText('уведомление')).toBeInTheDocument()
  })

  it('leaves out the skipped line when nothing was skipped', () => {
    renderKit(<RevertReport reverted={1} skipped={[]} notUndone={[]} />)
    expect(screen.queryByText(/Пропущено/)).toBeNull()
    expect(screen.getByText('Не откатывается: 0')).toBeInTheDocument()
  })
})

describe('ContextChip', () => {
  it('is removed by its own named button, and fixed without onRemove', async () => {
    const onRemove = vi.fn()
    renderKit(
      <>
        <ContextChip label="3 транзакции" onRemove={onRemove} />
        <ContextChip label="Деньги" />
      </>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Убрать «3 транзакции»' }))
    expect(onRemove).toHaveBeenCalledOnce()
    expect(screen.getAllByRole('button')).toHaveLength(1)
  })
})

describe('ToolCallRow', () => {
  it('names the state for screen readers and opens its details', async () => {
    renderKit(
      <>
        <ToolCallRow
          name="query_transactions"
          detail="9 вызовов"
          state="done"
          risk="R"
          durationMs={2100}
        />
        <ToolCallRow name="plan_x" state="failed">
          args
        </ToolCallRow>
      </>,
    )
    expect(screen.getByText('готово')).toBeInTheDocument()
    expect(screen.getByText('2,1 s')).toBeInTheDocument()
    expect(screen.getByText('ошибка')).toBeInTheDocument()
    const details = screen.getByText('plan_x').closest('details')
    expect(details).not.toHaveAttribute('open')
    await userEvent.click(screen.getByText('plan_x'))
    expect(details).toHaveAttribute('open')
  })
})
