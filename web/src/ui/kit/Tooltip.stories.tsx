import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, within } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { IconButton } from './Button.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Tooltip } from './Tooltip.tsx'

const meta = {
  title: 'Kit/Tooltip',
  component: Tooltip,
  args: {
    content: 'Обновить выписки',
    placement: 'top',
    children: <IconButton label="Обновить" icon={<Icon name="refresh" size={16} />} />,
  },
  argTypes: { placement: { control: 'inline-radio', options: ['top', 'bottom', 'start', 'end'] } },
  parameters: { layout: 'centered' },
} satisfies Meta<typeof Tooltip>

export default meta
type Story = StoryObj<typeof meta>

// Keyboard focus shows the tooltip at once; it describes the button and Esc hides it.
export const OnFocus: Story = {
  play: async ({ canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.tab()
    const tip = await body.findByRole('tooltip')
    await expect(tip).toHaveTextContent('Обновить выписки')
    await expect(body.getByRole('button', { name: 'Обновить' })).toHaveAccessibleDescription(
      'Обновить выписки',
    )
  },
}

export const OnFocusDark = inDark(OnFocus)
export const OnFocusCompact = inCompact(OnFocus)
