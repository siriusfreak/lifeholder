import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client.ts'
import { I18nProvider } from '../../i18n/I18nProvider.tsx'
import { Amount } from './Amount.tsx'
import { Card } from './Card.tsx'
import { ActorChip, Chip, RiskChip, StatusChip } from './Chip.tsx'
import { DiffView } from './DiffView.tsx'
import { KpiStrip } from './KpiStrip.tsx'
import { type QueryLike, QueryState } from './QueryState.tsx'
import { renderKit } from './testing.tsx'

describe('chips', () => {
  it('Chip and StatusChip carry their words; the dot is decoration', () => {
    renderKit(
      <>
        <Chip tone="private">Приватно</Chip>
        <StatusChip tone="danger">Просрочено</StatusChip>
      </>,
    )
    expect(screen.getByText('Приватно').closest('.kit-chip')).toHaveAttribute(
      'data-tone',
      'private',
    )
    expect(screen.getByText('Просрочено')).toHaveAttribute('data-tone', 'danger')
  })

  it('RiskChip says the fixed words; compact keeps them as its name', () => {
    renderKit(
      <>
        <RiskChip risk="C2" />
        <RiskChip risk="X" compact />
      </>,
    )
    expect(screen.getByText('общее или массово')).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Риск X: внешнее, необратимо' })).toHaveTextContent('X')
  })

  it('ActorChip names who acted, with the kind for the agent and rules', () => {
    renderKit(
      <>
        <ActorChip kind="human" name="Борис" member="b" />
        <ActorChip kind="agent" name="Claude · Ноутбук Анны" />
      </>,
    )
    expect(screen.getByText('Борис').parentElement).toHaveTextContent('ББорис')
    expect(screen.getByText('Claude · Ноутбук Анны').parentElement).toHaveTextContent(
      'Агент: Claude · Ноутбук Анны',
    )
  })
})

describe('Card and KpiStrip', () => {
  it('a titled card is a region named by its heading', () => {
    renderKit(
      <Card title="Ближайшие платежи" count={3} actions={<a href="/x">Все</a>}>
        <p>…</p>
      </Card>,
    )
    const region = screen.getByRole('region', { name: 'Ближайшие платежи' })
    expect(within(region).getByRole('heading', { level: 2 })).toHaveTextContent('Ближайшие платежи')
    expect(within(region).getByRole('link', { name: 'Все' })).toBeInTheDocument()
  })

  it('KPIs are terms and definitions', () => {
    renderKit(
      <KpiStrip
        label="Итоги месяца"
        items={[
          { id: 'out', label: 'Расходы', value: '2 840,00 €' },
          {
            id: 'in',
            label: 'Доходы',
            value: '6 400,00 €',
            sub: 'как в октябре',
            tone: 'positive',
          },
        ]}
      />,
    )
    const list = screen.getByRole('group', { name: 'Итоги месяца' })
    expect(
      within(list)
        .getAllByRole('term')
        .map((t) => t.textContent),
    ).toEqual(['Расходы', 'Доходы'])
    expect(
      within(list)
        .getAllByRole('definition')
        .map((d) => d.textContent),
    ).toEqual(['2 840,00 €', '6 400,00 €', 'как в октябре'])
  })

  it('caps the figures per row with columns', () => {
    const items = ['a', 'b', 'c', 'd'].map((id) => ({ id, label: id, value: '1' }))
    const { container, rerender } = renderKit(<KpiStrip items={items} columns={2} />)
    const strip = () => container.querySelector('dl') as HTMLElement
    expect(strip().style.getPropertyValue('--cols')).toBe('2')
    rerender(<KpiStrip items={items} />)
    expect(strip().style.getPropertyValue('--cols')).toBe('4')
  })
})

describe('Amount', () => {
  it('prints U+2212 for money out, a plus on request, mono and unwrapped', () => {
    renderKit(
      <>
        <Amount value="-62.40" />
        <Amount value="6400" sign="always" />
      </>,
    )
    const out = screen.getByText(/62,40/)
    expect(out.textContent?.startsWith('−')).toBe(true)
    const inc = screen.getByText(/6\s400,00/)
    expect(inc.textContent?.startsWith('+')).toBe(true)
    expect(inc).toHaveAttribute('data-tone', 'in')
  })

  it('is masked with a spoken label in privacy mode', () => {
    render(
      <I18nProvider initialLocale="ru" maskMoney>
        <Amount value="-62.40" />
      </I18nProvider>,
    )
    const masked = screen.getByRole('img', { name: 'сумма скрыта' })
    expect(masked).toHaveTextContent('•••')
    expect(masked.textContent).not.toMatch(/62/)
  })
})

describe('QueryState', () => {
  const q = (over: Partial<QueryLike<string[]>>): QueryLike<string[]> => ({
    data: undefined,
    isPending: false,
    isError: false,
    error: null,
    refetch: () => undefined,
    fetchStatus: 'idle',
    ...over,
  })
  const show = (query: QueryLike<string[]>) =>
    renderKit(
      <QueryState
        query={query}
        isEmpty={(d) => d.length === 0}
        empty={{ title: 'Чеков пока нет', message: 'Сфотографируйте чек.' }}
      >
        {(d) => (
          <ul>
            {d.map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
        )}
      </QueryState>,
    )

  it('loading: a busy status, not the shapes', () => {
    show(q({ isPending: true, fetchStatus: 'fetching' }))
    expect(screen.getByRole('status', { name: 'Загрузка…' })).toHaveAttribute('aria-busy', 'true')
  })

  it('offline: waits for the network', () => {
    show(q({ isPending: true, fetchStatus: 'paused' }))
    expect(screen.getByText('Нет сети').closest('[role="status"]')).toBeInTheDocument()
    expect(screen.queryByRole('status', { name: 'Загрузка…' })).not.toBeInTheDocument()
  })

  it('error: the reason and «Повторить», which refetches', async () => {
    const refetch = vi.fn()
    show(
      q({
        isError: true,
        error: new ApiError({ type: 'about:blank', title: 'Service Unavailable', status: 503 }),
        refetch,
      }),
    )
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('Не загрузилось')
    expect(alert).toHaveTextContent('ошибка сервера, попробуйте позже')
    await userEvent.click(within(alert).getByRole('button', { name: 'Повторить' }))
    expect(refetch).toHaveBeenCalledOnce()
  })

  it('empty, then data', () => {
    const { unmount } = show(q({ data: [] }))
    expect(screen.getByText('Чеков пока нет')).toBeInTheDocument()
    unmount()
    show(q({ data: ['REWE'] }))
    expect(screen.getByRole('listitem')).toHaveTextContent('REWE')
  })
})

describe('DiffView', () => {
  it('a table of field, before and after, grouped by record; old is deleted, new inserted', () => {
    renderKit(
      <DiffView
        label="Что изменится"
        records={[
          {
            key: 'a',
            title: 'REWE Markt · 03.10.',
            amount: '−62,40 €',
            rows: [{ field: 'Категория', before: null, after: 'Lebensmittel' }],
          },
          {
            key: 'b',
            title: 'Bäckerei Schmidt · 11.10.',
            rows: [
              { field: 'Категория', before: 'Essen gehen', after: 'Lebensmittel' },
              { field: 'Чья', before: 'Моя', after: 'Общая' },
            ],
          },
        ]}
        more="ещё 11 изменений"
      />,
    )
    const table = screen.getByRole('table', { name: 'Что изменится' })
    expect(
      within(table)
        .getAllByRole('columnheader')
        .map((c) => c.textContent),
    ).toEqual(['Поле', 'Было', 'Станет'])
    // The record names head their row groups, each field heads its row.
    expect(
      within(table)
        .getAllByRole('rowheader')
        .map((c) => c.textContent),
    ).toEqual([
      'REWE Markt · 03.10.−62,40 €',
      'Категория',
      'Bäckerei Schmidt · 11.10.',
      'Категория',
      'Чья',
    ])
    expect(within(table).getByText('REWE Markt · 03.10.')).toBeInTheDocument()
    expect(within(table).getByText('нет')).toBeInTheDocument()
    expect(
      within(table)
        .getAllByRole('deletion')
        .map((d) => d.textContent),
    ).toEqual(['Essen gehen', 'Моя'])
    expect(
      within(table)
        .getAllByRole('insertion')
        .map((d) => d.textContent),
    ).toEqual(['Lebensmittel', 'Lebensmittel', 'Общая'])
    expect(within(table).getByText('ещё 11 изменений')).toBeInTheDocument()
  })
})
