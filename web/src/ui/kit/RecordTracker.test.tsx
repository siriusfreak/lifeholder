import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import {
  ActionStrip,
  groupRows,
  ProposalsInbox,
  RecordList,
  type RecordListProps,
  RecordTracker,
} from './RecordTracker.tsx'
import { renderKit } from './testing.tsx'

interface Row {
  id: string
  name: string
  next?: string
  amount: string
  suggested?: boolean
}

const ROWS: Row[] = [
  { id: 'a', name: 'Muster Strom', next: '2026-12-01', amount: '60,00 €' },
  { id: 'b', name: 'Muster Telekom', next: '2026-12-05', amount: '39,95 €', suggested: true },
  { id: 'c', name: 'Muster Cloud', next: '2027-01-21', amount: '2,99 €' },
  { id: 'd', name: 'Muster Stream', amount: '9,99 €' },
]

function List(props: Partial<RecordListProps<Row>> & { onDecide?: (id: string) => void }) {
  const [openId, setOpenId] = useState<string | null>(null)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  return (
    <>
      <RecordList<Row>
        label="Подписки"
        rows={ROWS}
        rowKey={(r) => r.id}
        rowTestId="row"
        titleLabel="Подписка"
        title={(r) => r.name}
        rowName={(r) => r.name}
        columns={[{ id: 'amount', label: 'В месяц', align: 'end', render: (r) => r.amount }]}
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
        decisions={(r) =>
          r.suggested
            ? [{ label: 'Подтвердить', primary: true, onPress: () => props.onDecide?.(r.id) }]
            : undefined
        }
        foot="4 подписки"
        {...props}
      />
      <output data-testid="open">{openId ?? ''}</output>
      <output data-testid="selected">{[...selected].join(',')}</output>
    </>
  )
}

describe('RecordList', () => {
  it('puts a row’s data attributes on it', () => {
    renderKit(<List rowData={(r) => ({ state: r.suggested ? 'suggested' : undefined })} />)
    const rows = screen.getAllByTestId('row')
    expect(rows.find((r) => r.dataset.id === 'b')).toHaveAttribute('data-state', 'suggested')
    expect(rows.find((r) => r.dataset.id === 'a')).not.toHaveAttribute('data-state')
  })

  it('groups the rows by month, the ones without a date last', () => {
    renderKit(<List groupBy={{ date: (r) => r.next, unit: 'month' }} />)
    const groups = screen.getAllByRole('rowheader')
    expect(groups.map((g) => g.textContent)).toEqual(['Декабрь 20262', 'Январь 20271', 'Без даты1'])
  })

  it('groups by day too, and keeps explicit groups as they come', () => {
    expect(groupRows(ROWS, (r) => r.next, 'day').map((g) => g.key)).toEqual([
      '2026-12-01',
      '2026-12-05',
      '2027-01-21',
      '',
    ])
    renderKit(
      <List
        groups={[
          { id: 'main', rows: ROWS.slice(0, 3) },
          { id: 'ending', label: 'Завершаются', rows: ROWS.slice(3) },
        ]}
      />,
    )
    expect(screen.getAllByRole('rowheader').map((g) => g.textContent)).toEqual(['Завершаются1'])
  })

  it('opens a row by its button, moves with J/K and selects with X', async () => {
    const { user } = renderKit(<List />)
    await user.click(screen.getByRole('button', { name: /^Muster Telekom/ }))
    expect(screen.getByTestId('open')).toHaveTextContent('b')
    // While a record is open, J/K move the open record.
    await user.keyboard('j')
    expect(screen.getByTestId('open')).toHaveTextContent('c')
    await user.keyboard('k')
    await user.keyboard('k')
    expect(screen.getByTestId('open')).toHaveTextContent('a')
    await user.keyboard('x')
    expect(screen.getByTestId('selected')).toHaveTextContent('a')
    const current = screen.getAllByTestId('row').find((r) => r.dataset.id === 'a')
    expect(current).toHaveAttribute('aria-current', 'true')
  })

  it('ends J then K on the record it started from, before the list re-renders', async () => {
    const { user } = renderKit(<List />)
    await user.click(screen.getByRole('button', { name: /^Muster Telekom/ }))
    const key = (k: string, code: string) =>
      document.dispatchEvent(new KeyboardEvent('keydown', { key: k, code, bubbles: true }))
    // Both keys land before React renders the first move.
    act(() => {
      key('j', 'KeyJ')
      key('k', 'KeyK')
    })
    expect(screen.getByTestId('open')).toHaveTextContent('b')
    act(() => {
      key('j', 'KeyJ')
      key('j', 'KeyJ')
    })
    expect(screen.getByTestId('open')).toHaveTextContent('d')
    await user.keyboard('k')
    expect(screen.getByTestId('open')).toHaveTextContent('c')
  })

  it('moves a cursor without opening, and ↵ opens it', async () => {
    const { user } = renderKit(<List />)
    screen.getByRole('button', { name: /^Muster Strom/ }).focus()
    await user.keyboard('j')
    expect(screen.getByRole('button', { name: /^Muster Telekom/ })).toHaveFocus()
    expect(screen.getByTestId('open')).toHaveTextContent('')
    await user.keyboard('{Enter}')
    expect(screen.getByTestId('open')).toHaveTextContent('b')
  })

  it('puts a row’s decisions on the row without opening it', async () => {
    const decide = vi.fn()
    const { user } = renderKit(<List onDecide={decide} />)
    const row = screen.getAllByTestId('row').find((r) => r.dataset.id === 'b') as HTMLElement
    await user.click(within(row).getByRole('button', { name: 'Подтвердить' }))
    expect(decide).toHaveBeenCalledWith('b')
    expect(screen.getByTestId('open')).toHaveTextContent('')
  })

  it('unfolds a row’s details and sorts by a column', async () => {
    const sort = vi.fn()
    const { user } = renderKit(
      <List
        expand={(r) => (r.id === 'b' ? <p>Борис вернул 4,50 €</p> : null)}
        columns={[
          { id: 'amount', label: 'В месяц', align: 'end', sortable: true, render: (r) => r.amount },
        ]}
        sort={{ column: 'amount', dir: 'asc' }}
        onSort={sort}
      />,
    )
    expect(screen.queryByText('Борис вернул 4,50 €')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Показать подробности' }))
    expect(screen.getByText('Борис вернул 4,50 €')).toBeVisible()
    expect(screen.getByRole('columnheader', { name: /В месяц/ })).toHaveAttribute(
      'aria-sort',
      'ascending',
    )
    await user.click(screen.getByRole('button', { name: /В месяц/ }))
    expect(sort).toHaveBeenCalledWith({ column: 'amount', dir: 'desc' })
  })

  it('puts only the first visible figure beside the name on a card, the others on named lines', () => {
    renderKit(
      <List
        columns={[
          { id: 'plan', label: 'План', align: 'end', priority: 'low', render: () => '1,00 €' },
          { id: 'spent', label: 'Потрачено', align: 'end', render: (r) => r.amount },
          { id: 'left', label: 'Осталось', align: 'end', render: () => '2,00 €' },
        ]}
      />,
    )
    const [row] = screen.getAllByTestId('row')
    const cell = (col: string) => row?.querySelector(`td[data-col="${col}"]`)
    expect(cell('plan')?.getAttribute('data-card')).toBe('line')
    expect(cell('spent')?.getAttribute('data-card')).toBe('lead')
    expect(cell('spent')?.hasAttribute('data-label')).toBe(false)
    expect(cell('left')?.getAttribute('data-card')).toBe('line')
    expect(cell('left')?.getAttribute('data-label')).toBe('Осталось')
  })

  it('shows a status in place of the rows and offers the density switch', async () => {
    const density = vi.fn()
    const { user } = renderKit(
      <List status={<p>Загрузка…</p>} density={{ value: 'comfortable', onChange: density }} />,
    )
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.getByText('Загрузка…')).toBeVisible()
    await user.click(screen.getByRole('radio', { name: 'Плотно' }))
    expect(density).toHaveBeenCalledWith('compact')
  })
})

describe('ActionStrip and ProposalsInbox', () => {
  it('lists what needs action with one button each, and runs the checks', async () => {
    const check = vi.fn()
    const decide = vi.fn()
    const { user } = renderKit(
      <RecordTracker
        actions={
          <ActionStrip
            stamp="проверено в 06:00"
            onCheck={check}
            items={[
              {
                id: 'tk',
                urgent: true,
                chip: { label: 'до 5 дек.', tone: 'warn' },
                text: 'Muster Telekom — расторгнуть',
                amount: '39,95 €',
                action: { label: 'Решить', onPress: decide },
              },
            ]}
          />
        }
        proposals={
          <ProposalsInbox count={2} batch={{ label: 'Принять все C1 и C2 (1)', onPress: vi.fn() }}>
            <p>план</p>
          </ProposalsInbox>
        }
        list={<p>список</p>}
      />,
    )
    const strip = screen.getByRole('region', { name: 'Требует действия' })
    expect(within(strip).getByTestId('action-item')).toHaveAttribute('data-urgent')
    await user.click(within(strip).getByRole('button', { name: 'Решить' }))
    expect(decide).toHaveBeenCalledOnce()
    await user.click(within(strip).getByRole('button', { name: 'Проверить сейчас' }))
    expect(check).toHaveBeenCalledOnce()
    const inbox = screen.getByRole('region', { name: 'Предложения агента' })
    expect(inbox).toHaveTextContent('2')
    expect(within(inbox).getByRole('button', { name: 'Принять все C1 и C2 (1)' })).toBeVisible()
  })

  it('shows nothing when nothing needs action and no plan is open', () => {
    renderKit(
      <RecordTracker
        actions={<ActionStrip items={[]} />}
        proposals={
          <ProposalsInbox count={0}>
            <p>план</p>
          </ProposalsInbox>
        }
        list={<p>список</p>}
      />,
    )
    expect(screen.queryByRole('region')).toBeNull()
  })
})

describe('RecordTracker card layout', () => {
  // Vitest stubs CSS and jsdom does no layout, so the rule is read from the stylesheet: on a phone
  // a fixed column (a date's sm) takes the card's whole line. The narrowed widths of the wider
  // container rules are `[data-width="sm"]:not([data-align="end"])`, three attributes and classes
  // deep: the card's rule needs as many and must come after them, or «05.12.2026» shows «05.12.2…».
  const css = readFileSync(resolve(import.meta.dirname, 'RecordTracker.css'), 'utf8').replace(
    /\/\*[\s\S]*?\*\//g,
    '',
  )

  it('gives a fixed column the whole line of a phone card', () => {
    const phone = css.indexOf('@container kit-tracker (max-width: 679px)')
    expect(phone).toBeGreaterThan(css.indexOf('@container kit-tracker (max-width: 759px)'))
    expect(phone).toBeGreaterThan(css.indexOf('@container kit-tracker (max-width: 959px)'))
    const rule = /\.kit-record-tracker-row \.kit-record-tracker-c\[data-width\]\s*\{([^}]*)\}/.exec(
      css.slice(phone),
    )?.[1]
    expect(rule).toMatch(/width:\s*auto/)
    expect(rule).toMatch(/grid-column:\s*1 \/ -1/)
  })
})
