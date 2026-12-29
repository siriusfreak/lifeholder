import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn, within } from 'storybook/test'
import { BulkBar } from './BulkBar.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/BulkBar',
  component: BulkBar,
  args: {
    count: 3,
    meta: (
      <>
        <span>C1 · C2 · 16 изм.</span>
        <span>1 план меняет видимость</span>
      </>
    ),
    actions: [
      { label: 'Принять 3', primary: true, shortcut: '⌘↵', onPress: fn() },
      { label: 'Отклонить…', onPress: fn() },
    ],
    onClear: fn(),
  },
} satisfies Meta<typeof BulkBar>

export default meta
type Story = StoryObj<typeof meta>

export const Selection: Story = {
  play: async ({ canvasElement, args, userEvent }) => {
    const c = within(canvasElement)
    const bar = c.getByRole('toolbar', { name: 'Действия с выбранным' })
    await userEvent.click(within(bar).getByRole('button', { name: /Принять 3/ }))
    await expect(args.actions[0]?.onPress).toHaveBeenCalled()
    await userEvent.click(within(bar).getByRole('button', { name: 'Снять выбор' }))
    await expect(args.onClear).toHaveBeenCalled()
  },
}
export const SelectionDark = inDark(Selection)
export const SelectionCompact = inCompact(Selection)
