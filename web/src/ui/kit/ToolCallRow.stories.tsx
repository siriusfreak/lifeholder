import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, within } from 'storybook/test'
import { inCompact, inDark } from './showcase/modes.ts'
import { ToolCallRow } from './ToolCallRow.tsx'

const meta = {
  title: 'Kit/ToolCallRow',
  component: ToolCallRow,
  args: {
    name: 'plan_transactions_edit',
    detail: '4 строки',
    state: 'done',
    risk: 'C1',
    durationMs: 1240,
  },
} satisfies Meta<typeof ToolCallRow>

export default meta
type Story = StoryObj<typeof meta>

export const Done: Story = {
  play: async ({ canvasElement }) => {
    const c = within(canvasElement)
    await expect(c.getByText('plan_transactions_edit')).toBeInTheDocument()
    await expect(c.getByText('готово')).toBeInTheDocument()
  },
}
export const DoneDark = inDark(Done)
export const DoneCompact = inCompact(Done)

export const Running: Story = {
  render: () => <ToolCallRow name="query_transactions" detail="октябрь" state="running" risk="R" />,
}
export const Failed: Story = { args: { state: 'failed', detail: 'stale_plan' } }

export const WithArguments: Story = {
  args: { children: <code>{'{"month":"2026-10","rows":4}'}</code> },
  play: async ({ canvasElement, userEvent }) => {
    const c = within(canvasElement)
    await userEvent.click(c.getByText('plan_transactions_edit'))
    await expect(c.getByText('{"month":"2026-10","rows":4}')).toBeVisible()
  },
}
