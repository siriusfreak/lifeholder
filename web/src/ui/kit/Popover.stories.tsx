import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, waitFor, within } from 'storybook/test'
import { Button } from './Button.tsx'
import { Popover, PopoverTrigger } from './Popover.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/Popover',
  component: Popover,
  args: { label: 'Что такое «Общее»', placement: 'bottom start', children: null },
  render: (args) => (
    <PopoverTrigger>
      <Button variant="ghost">Что такое «Общее»?</Button>
      <Popover {...args}>
        {(close) => (
          <>
            <p>Общие записи видят оба участника домохозяйства.</p>
            <Button size="sm" onPress={close}>
              Понятно
            </Button>
          </>
        )}
      </Popover>
    </PopoverTrigger>
  ),
} satisfies Meta<typeof Popover>

export default meta
type Story = StoryObj<typeof meta>

// Focus moves into the panel; Esc closes it and focus returns to the trigger.
export const Open: Story = {
  play: async ({ canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: 'Что такое «Общее»?' })
    await userEvent.click(trigger)
    const dialog = await body.findByRole('dialog', { name: 'Что такое «Общее»' })
    await expect(dialog).toHaveTextContent('видят оба участника')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
    await userEvent.click(trigger)
    await body.findByRole('dialog')
  },
}

export const OpenDark = inDark(Open)
export const OpenCompact = inCompact(Open)
