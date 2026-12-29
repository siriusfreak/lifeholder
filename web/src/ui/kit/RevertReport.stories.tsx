import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, within } from 'storybook/test'
import { ContextChip } from './ContextChip.tsx'
import { RevertReport } from './RevertReport.tsx'
import { inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'
import { ToolCallRow } from './ToolCallRow.tsx'

// The small agent parts: what a revert did, a removable context chip and a tool call row.
const meta = {
  title: 'Kit/Agent parts',
  component: RevertReport,
  args: {
    reverted: 4,
    skipped: [{ label: 'Spotify Family', reason: 'changed_since' }],
    notUndone: [],
  },
} satisfies Meta<typeof RevertReport>

export default meta
type Story = StoryObj<typeof meta>

export const Report: Story = {
  play: async ({ canvasElement }) => {
    const c = within(canvasElement)
    await expect(c.getByRole('list', { name: 'Что сделал откат' })).toBeInTheDocument()
    await expect(c.getByText('Spotify Family — изменена после')).toBeInTheDocument()
  },
}

export const All: Story = {
  render: () => (
    <Showcase>
      <Variant title="RevertReport" layout="grid">
        <RevertReport reverted={11} skipped={[]} notUndone={[]} />
        <RevertReport
          reverted={2}
          skipped={[
            { label: 'REWE Markt, 03.09.', reason: 'changed_since' },
            { label: 'Lidl, 04.09.', reason: 'deleted' },
          ]}
          notUndone={['уведомление в календаре']}
        />
      </Variant>
      <Variant title="ContextChip">
        <ContextChip label="3 транзакции" onRemove={() => {}} />
        <ContextChip label="Ноябрь 2026" onRemove={() => {}} />
        <ContextChip label="Деньги → Транзакции" />
      </Variant>
      <Variant title="ToolCallRow" layout="stack">
        <ToolCallRow
          name="query_transactions"
          detail="9 вызовов"
          state="done"
          risk="R"
          durationMs={2100}
        />
        <ToolCallRow
          name="plan_transactions_edit"
          detail="4 строки"
          state="done"
          risk="P"
          durationMs={300}
        >
          {'{"filter": {"merchant": "REWE"}}'}
        </ToolCallRow>
        <ToolCallRow name="plan_task_update" state="running" />
        <ToolCallRow name="apply_changes" detail="stale_plan" state="failed" />
      </Variant>
    </Showcase>
  ),
}

export const AllDark = inDark(All)
