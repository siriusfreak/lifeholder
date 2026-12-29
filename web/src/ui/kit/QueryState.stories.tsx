import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn } from 'storybook/test'
import { ApiError } from '../../api/client.ts'
import { Button } from './Button.tsx'
import { Card } from './Card.tsx'
import {
  EmptyState,
  ErrorState,
  OfflineState,
  type QueryLike,
  QueryState,
  Skeleton,
} from './QueryState.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const unavailable = new ApiError({ type: 'about:blank', title: 'Service Unavailable', status: 503 })

function query(over: Partial<QueryLike<string[]>>): QueryLike<string[]> {
  return {
    data: undefined,
    isPending: false,
    isError: false,
    error: null,
    refetch: fn(),
    fetchStatus: 'idle',
    ...over,
  }
}

const list = (rows: string[]) => (
  <ul>
    {rows.map((r) => (
      <li key={r}>{r}</li>
    ))}
  </ul>
)

const meta = {
  title: 'Kit/QueryState',
  component: QueryState<string[]>,
  args: {
    query: query({ data: ['REWE Markt', 'Netflix', 'Deutsche Bahn'] }),
    children: list,
    isEmpty: (rows: string[]) => rows.length === 0,
  },
} satisfies Meta<typeof QueryState<string[]>>

export default meta
type Story = StoryObj<typeof meta>

export const Data: Story = {}
export const Loading: Story = {
  args: { query: query({ isPending: true, fetchStatus: 'fetching' }) },
}
export const Failed: Story = {
  args: { query: query({ isError: true, error: unavailable }) },
  play: async ({ args, canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole('button', { name: 'Повторить' }))
    await expect(args.query.refetch).toHaveBeenCalled()
  },
}
export const Offline: Story = { args: { query: query({ isPending: true, fetchStatus: 'paused' }) } }
export const Empty: Story = {
  args: {
    query: query({ data: [] }),
    empty: {
      title: 'Чеков пока нет',
      message: 'Сфотографируйте чек, и он появится здесь.',
      actions: <Button variant="pri">Фото чека</Button>,
    },
  },
}

export const States: Story = {
  render: () => (
    <Showcase>
      <Variant title="Пусто, ошибка, нет сети" layout="grid" align="start">
        <Card title="Пусто">
          <EmptyState title="Здесь пока ничего нет" message="Добавьте первую запись." />
        </Card>
        <Card title="Ошибка">
          <ErrorState error={unavailable} onRetry={fn()} />
        </Card>
        <Card title="Нет сети">
          <OfflineState onRetry={fn()} />
        </Card>
      </Variant>
      <Variant title="В строку" layout="stack">
        <EmptyState inline title="Нет транзакций за октябрь" code="0 из 214" />
        <ErrorState inline error={unavailable} onRetry={fn()} />
      </Variant>
      <Variant title="Загрузка" layout="stack">
        <Skeleton rows={3} />
      </Variant>
    </Showcase>
  ),
}

export const StatesDark = inDark(States)
export const StatesCompact = inCompact(States)
