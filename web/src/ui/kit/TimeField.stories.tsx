import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect } from 'storybook/test'
import { TimeField } from './TimeField.tsx'

function Controlled({ initial }: { initial: number | null }) {
  const [v, setV] = useState<number | null>(initial)
  return (
    <>
      <TimeField label="Тихие часы с" value={v} onChange={setV} />
      <output data-testid="minutes">{v ?? '—'}</output>
    </>
  )
}

const meta = {
  title: 'Kit/TimeField',
  component: Controlled,
  args: { initial: 22 * 60 },
} satisfies Meta<typeof Controlled>

export default meta
type Story = StoryObj<typeof meta>

// Hours and minutes, always 24-hour; the value is minutes after midnight.
export const Playground: Story = {
  play: async ({ canvas, userEvent }) => {
    const [hour] = canvas.getAllByRole('spinbutton')
    if (!hour) throw new Error('no hour segment')
    await userEvent.click(hour)
    await userEvent.keyboard('{ArrowUp}')
    await expect(canvas.getByTestId('minutes')).toHaveTextContent('1380')
  },
}

export const Empty: Story = { args: { initial: null } }
