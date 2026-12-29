import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, waitFor, within } from 'storybook/test'
import { Button } from './Button.tsx'
import { SegmentedControl } from './SegmentedControl.tsx'
import { Sheet } from './Sheet.tsx'
import { inDark } from './showcase/modes.ts'
import { Switch } from './Toggle.tsx'

// mobile/mobile-home.html, «Ещё»: the other hubs and the profile in a sheet from the bottom.
function Demo() {
  const [open, setOpen] = useState(false)
  const [scope, setScope] = useState('household')
  return (
    <>
      <Button onPress={() => setOpen(true)}>Ещё</Button>
      <Sheet title="Ещё" isOpen={open} onOpenChange={setOpen}>
        <SegmentedControl
          label="Чьи данные"
          block
          value={scope}
          onChange={setScope}
          options={[
            { value: 'mine', label: 'Мои' },
            { value: 'household', label: 'Общие' },
            { value: 'all', label: 'Все' },
          ]}
        />
        <Switch description="На экране вместо сумм •••,•• €">Скрывать суммы</Switch>
      </Sheet>
    </>
  )
}

const meta = { title: 'Kit/Sheet', component: Demo } satisfies Meta<typeof Demo>

export default meta
type Story = StoryObj<typeof meta>

export const Open: Story = {
  parameters: { viewport: { defaultViewport: 'mobile1' } },
  play: async ({ canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: 'Ещё' })
    await userEvent.click(trigger)
    const sheet = await body.findByRole('dialog', { name: 'Ещё' })
    await expect(within(sheet).getByRole('switch', { name: /Скрывать суммы/ })).not.toBeChecked()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Закрыть' }))
    await waitFor(() => expect(trigger).toHaveFocus())
    await userEvent.click(trigger)
    await body.findByRole('dialog')
  },
}

export const OpenDark = inDark(Open)
