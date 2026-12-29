import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ToolCallRow } from './ToolCallRow.tsx'
import { renderKit } from './testing.tsx'

describe('ToolCallRow', () => {
  it('says the state in words, the class and how long it took', () => {
    renderKit(
      <ToolCallRow
        name="query_transactions"
        detail="октябрь"
        state="done"
        risk="R"
        durationMs={1240}
      />,
    )
    expect(screen.getByText('query_transactions')).toBeInTheDocument()
    expect(screen.getByText('готово')).toBeInTheDocument()
    expect(screen.getByText('R')).toBeInTheDocument()
    expect(screen.getByText('1,2 s')).toBeInTheDocument()
  })

  it('opens to show what the call was given', async () => {
    const { user } = renderKit(
      <ToolCallRow name="plan_task_update" state="failed">
        <code>args</code>
      </ToolCallRow>,
    )
    expect(screen.getByText('ошибка')).toBeInTheDocument()
    expect(screen.getByText('args')).not.toBeVisible()
    await user.click(screen.getByText('plan_task_update'))
    expect(screen.getByText('args')).toBeVisible()
  })
})
