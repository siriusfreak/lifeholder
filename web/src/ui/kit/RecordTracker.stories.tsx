import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, within } from 'storybook/test'
import { Amount } from './Amount.tsx'
import { Avatar } from './Avatar.tsx'
import { StatusChip } from './Chip.tsx'
import { KpiStrip } from './KpiStrip.tsx'
import {
  ActionStrip,
  type ListDensity,
  ProposalsInbox,
  RecordList,
  RecordTracker,
} from './RecordTracker.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

interface Sub {
  id: string
  name: string
  meta: string
  next: string
  amount: string
  status: 'active' | 'suggested' | 'ending'
  who: 'a' | 'b'
}

const SUBS: Sub[] = [
  {
    id: 'dt',
    name: 'Deutschlandticket ×2',
    meta: 'Транспорт · ING …7730',
    next: '2026-12-01',
    amount: '126.00',
    status: 'active',
    who: 'a',
  },
  {
    id: 'tk',
    name: 'Muster Telekom L',
    meta: 'Связь · договор до 05.01.2027',
    next: '2026-12-05',
    amount: '39.95',
    status: 'active',
    who: 'a',
  },
  {
    id: 'au',
    name: 'Muster Hörbuch',
    meta: 'предложение агента',
    next: '2026-12-14',
    amount: '9.95',
    status: 'suggested',
    who: 'a',
  },
  {
    id: 'ic',
    name: 'Muster Cloud 200 ГБ',
    meta: 'Сервисы · Visa …0918',
    next: '2027-01-21',
    amount: '2.99',
    status: 'active',
    who: 'b',
  },
  {
    id: 'dp',
    name: 'Muster Stream',
    meta: 'Стриминг · расторгнута 02.11',
    next: '',
    amount: '9.99',
    status: 'ending',
    who: 'a',
  },
]

const STATUS = {
  active: <StatusChip tone="ok">активна</StatusChip>,
  suggested: <StatusChip tone="agent">предложение</StatusChip>,
  ending: <StatusChip tone="neutral">расторгнута</StatusChip>,
} as const

// obligations/obligations-subscriptions.html: «Требует действия», the KPIs, one plan and the
// list grouped by the month of the next charge, with a decision on the suggested row.
function Demo({ onDecide }: { onDecide: (id: string) => void }) {
  const [openId, setOpenId] = useState<string | null>(null)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const [density, setDensity] = useState<ListDensity>('comfortable')
  return (
    <RecordTracker
      actions={
        <ActionStrip
          stamp="проверено в 06:00"
          onCheck={fn()}
          items={[
            {
              id: 'tk',
              urgent: true,
              chip: { label: 'до 5 дек.', tone: 'warn' },
              text: 'Muster Telekom — расторгнуть, иначе продление на 12 мес.',
              amount: <Amount value="39.95" />,
              action: { label: 'Решить', onPress: () => setOpenId('tk') },
            },
            {
              id: 'sp',
              chip: { label: 'Складчина', tone: 'warn' },
              text: 'Muster Musik Family — Борис не вернул долю за ноябрь',
              amount: <Amount value="4.50" />,
              action: { label: 'Напомнить', onPress: fn() },
            },
          ]}
        />
      }
      kpis={
        <KpiStrip
          items={[
            {
              id: 'm',
              label: 'В месяц',
              value: <Amount value="229.53" />,
              sub: 'из них вернут 13,50 €',
            },
            {
              id: 'y',
              label: 'В год',
              value: <Amount value="2754.36" />,
              sub: 'Анна 1 412 · общие 1 342',
            },
            { id: 'n', label: 'Ближайшие 30 дней', value: '6 списаний', sub: '202,92 €' },
          ]}
        />
      }
      proposals={
        <ProposalsInbox count={1} hint="C3 принимается только по одному">
          <article className="card">Найдена новая подписка: Muster Hörbuch</article>
        </ProposalsInbox>
      }
      list={
        <RecordList
          label="Подписки"
          rows={SUBS}
          rowKey={(s) => s.id}
          rowTestId="tracker-row"
          titleLabel="Подписка"
          title={(s) => s.name}
          sub={(s) => s.meta}
          lead={(s) => s.name.slice(0, 2).toUpperCase()}
          rowName={(s) => s.name}
          groupBy={{ date: (s) => s.next || undefined, unit: 'month' }}
          columns={[
            {
              id: 'who',
              label: 'Кто платит',
              width: 'sm',
              priority: 'low',
              render: (s) => (
                <Avatar name={s.who === 'a' ? 'Анна' : 'Борис'} tone={s.who} size="sm" />
              ),
            },
            { id: 'status', label: 'Статус', width: 'md', render: (s) => STATUS[s.status] },
            {
              id: 'amount',
              label: 'В месяц',
              width: 'sm',
              align: 'end',
              render: (s) => <Amount value={s.amount} />,
            },
          ]}
          decisions={(s) =>
            s.status === 'suggested'
              ? [
                  { label: 'Подтвердить', primary: true, onPress: () => onDecide(s.id) },
                  { label: 'Не подписка', onPress: fn() },
                ]
              : undefined
          }
          tone={(s) =>
            s.status === 'suggested' ? 'agent' : s.status === 'ending' ? 'dim' : undefined
          }
          openId={openId}
          onOpen={setOpenId}
          selected={selected}
          onToggle={(id) =>
            setSelected((prev) => {
              const next = new Set(prev)
              if (next.has(id)) next.delete(id)
              else next.add(id)
              return next
            })
          }
          density={{ value: density, onChange: setDensity }}
          foot="5 подписок · итог в месяц 188,88 €"
        />
      }
      aside={<section className="card">Списания в декабре</section>}
    />
  )
}

const meta = {
  title: 'Kit/RecordTracker',
  component: Demo,
  args: { onDecide: fn() },
} satisfies Meta<typeof Demo>

export default meta
type Story = StoryObj<typeof meta>

export const Subscriptions: Story = {
  play: async ({ canvasElement, args, userEvent }) => {
    const c = within(canvasElement)
    await expect(c.getByRole('heading', { name: 'Требует действия' })).toBeVisible()
    await expect(c.getByText('Декабрь 2026')).toBeVisible()
    await expect(c.getByText('Без даты')).toBeVisible()
    await userEvent.click(c.getByRole('button', { name: 'Подтвердить' }))
    await expect(args.onDecide).toHaveBeenCalledWith('au')
    await userEvent.click(c.getByRole('button', { name: /^Muster Telekom L/ }))
    const rows = c.getAllByTestId('tracker-row')
    await expect(rows.find((r) => r.dataset.id === 'tk')).toHaveAttribute('aria-current', 'true')
  },
}
export const SubscriptionsDark = inDark(Subscriptions)
export const SubscriptionsCompact = inCompact(Subscriptions)

// The phone (mobile/mobile-money.html): the rows are cards, the decisions big buttons.
export const Phone: Story = {
  ...Subscriptions,
  parameters: { viewport: { defaultViewport: 'mobile1' } },
}
