import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, within } from 'storybook/test'
import { Amount } from './Amount.tsx'
import { Button } from './Button.tsx'
import { Chip } from './Chip.tsx'
import { RecordDrawer } from './RecordDrawer.tsx'
import { inDark } from './showcase/modes.ts'

type Tab = 'main' | 'receipts' | 'history'

// money/money-transactions.html, the docked drawer: a booking with its tabs and the form footer.
function Demo() {
  const [open, setOpen] = useState(true)
  const [tab, setTab] = useState<Tab>('main')
  const [i, setI] = useState(1)
  return (
    <>
      <Button onPress={() => setOpen(true)}>Открыть Muster GmbH</Button>
      <RecordDrawer
        open={open}
        onClose={() => setOpen(false)}
        kind="Транзакция"
        icon="card"
        title="Muster GmbH"
        amount={<Amount value="-480.00" size="xl" />}
        meta={
          <>
            <span>24.11.2026</span>
            <Chip>Musterbank Giro</Chip>
            <Chip tone="agent">изменено агентом</Chip>
          </>
        }
        byline="Claude · утвердила Анна · сегодня, 08:12"
        tabs={[
          { id: 'main', label: 'Основное', render: () => <p>Категория: Handwerker</p> },
          { id: 'receipts', label: 'Чеки', count: 1, render: () => <p>Rechnung RE 2026-311</p> },
          {
            id: 'history',
            label: 'История',
            count: 4,
            render: () => <p>категория нет → Handwerker</p>,
          },
        ]}
        tab={tab}
        onTabChange={setTab}
        nav={{
          onPrev: i > 0 ? () => setI(i - 1) : undefined,
          onNext: () => setI(i + 1),
          index: i,
          total: 15,
        }}
        footer={
          <>
            <Button variant="ghost" onPress={() => setOpen(false)}>
              Отменить
            </Button>
            <Button variant="pri">Сохранить</Button>
          </>
        }
      />
    </>
  )
}

const meta = { title: 'Kit/RecordDrawer', component: Demo } satisfies Meta<typeof Demo>

export default meta
type Story = StoryObj<typeof meta>

export const Transaction: Story = {
  play: async ({ canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const dialog = await body.findByRole('dialog', { name: 'Muster GmbH' })
    await expect(within(dialog).getByText('Категория: Handwerker')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('tab', { name: /История/ }))
    await expect(within(dialog).getByText('категория нет → Handwerker')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Следующая запись' }))
    await expect(within(dialog).getByText('3 из 15')).toBeInTheDocument()
  },
}

export const TransactionDark = inDark(Transaction)

export const Phone: Story = {
  parameters: { viewport: { defaultViewport: 'mobile1' } },
}
