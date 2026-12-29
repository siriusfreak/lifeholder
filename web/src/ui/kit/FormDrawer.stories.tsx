import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, within } from 'storybook/test'
import { Button } from './Button.tsx'
import { FormDrawer, FormRow } from './FormDrawer.tsx'
import { MoneyInput } from './MoneyInput.tsx'
import { Select } from './Select.tsx'
import { inDark } from './showcase/modes.ts'
import { TextField } from './TextField.tsx'

// shell/dialogs.html: adding a subscription by hand in a drawer instead of an inline form.
function Demo({ onSave }: { onSave: (v: { name: string; amount: string }) => void }) {
  const [open, setOpen] = useState(true)
  const [name, setName] = useState('Muster Zeitung')
  const [amount, setAmount] = useState('9,90')
  const [cadence, setCadence] = useState<string | null>('monthly')
  return (
    <>
      <Button onPress={() => setOpen(true)}>＋ Подписка</Button>
      <FormDrawer
        open={open}
        onClose={() => setOpen(false)}
        kind="Подписка"
        icon="repeat"
        title="Новая подписка"
        onSubmit={() => onSave({ name, amount })}
        footerStart={<Button variant="ghost">Удалить…</Button>}
      >
        <TextField label="Название" value={name} onChange={setName} />
        <FormRow>
          <MoneyInput label="Сумма" value={amount} onChange={setAmount} />
          <Select
            label="Период"
            value={cadence}
            onChange={setCadence}
            options={[
              { id: 'monthly', label: 'Ежемесячно' },
              { id: 'yearly', label: 'Раз в год' },
            ]}
          />
        </FormRow>
      </FormDrawer>
    </>
  )
}

const meta = {
  title: 'Kit/FormDrawer',
  component: Demo,
  args: { onSave: fn() },
} satisfies Meta<typeof Demo>

export default meta
type Story = StoryObj<typeof meta>

export const NewSubscription: Story = {
  play: async ({ args, userEvent }) => {
    const body = within(document.body)
    const dialog = body.getByRole('dialog', { name: 'Новая подписка' })
    await userEvent.click(within(dialog).getByRole('button', { name: /Сохранить/ }))
    await expect(args.onSave).toHaveBeenCalledWith({ name: 'Muster Zeitung', amount: '9,90' })
  },
}
export const NewSubscriptionDark = inDark(NewSubscription)

export const Phone: Story = {
  ...NewSubscription,
  parameters: { viewport: { defaultViewport: 'mobile1' } },
}
