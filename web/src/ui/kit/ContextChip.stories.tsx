import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn, within } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { ContextChip } from './ContextChip.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/ContextChip',
  component: ContextChip,
  args: {
    label: '3 транзакции',
    icon: <Icon name="card" size={12} />,
    onRemove: fn(),
  },
} satisfies Meta<typeof ContextChip>

export default meta
type Story = StoryObj<typeof meta>

export const Removable: Story = {
  play: async ({ canvasElement, args, userEvent }) => {
    const c = within(canvasElement)
    await userEvent.click(c.getByRole('button', { name: 'Убрать «3 транзакции»' }))
    await expect(args.onRemove).toHaveBeenCalled()
  },
}
export const RemovableDark = inDark(Removable)
export const RemovableCompact = inCompact(Removable)

export const Fixed: Story = {
  render: () => <ContextChip label="Деньги → Транзакции" />,
  play: async ({ canvasElement }) => {
    await expect(within(canvasElement).queryByRole('button')).toBeNull()
  },
}
