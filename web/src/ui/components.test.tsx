import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type ReactNode, useState } from 'react'
import { MemoryRouter } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../i18n/I18nProvider.tsx'
import { Drawer } from './Drawer.tsx'
import { FilterBar, FilterChip, FilterMenu, FilterSearch, OptionList } from './FilterBar.tsx'
import { Menu } from './Menu.tsx'
import { PeriodPicker } from './PeriodPicker.tsx'
import { type PeriodValue, periodLabel, stepPeriod, thisMonth } from './period.ts'
import { TabBar } from './TabBar.tsx'

function wrap(ui: ReactNode) {
  const user = userEvent.setup()
  const view = render(
    <I18nProvider initialLocale="ru">
      <MemoryRouter>{ui}</MemoryRouter>
    </I18nProvider>,
  )
  return { ...view, user }
}

function Period({
  initial,
  onChange,
}: {
  initial: PeriodValue
  onChange?: (v: PeriodValue) => void
}) {
  const [v, setV] = useState(initial)
  return (
    <PeriodPicker
      value={v}
      onChange={(x) => {
        setV(x)
        onChange?.(x)
      }}
    />
  )
}

describe('PeriodPicker', () => {
  const now = new Date()
  const last = stepPeriod(thisMonth(now), -1)

  it('steps with the arrows and ←/→ on the trigger, never into the future', async () => {
    const { user } = wrap(<Period initial={last} />)
    const trigger = screen.getByTestId('period-picker')
    expect(trigger).toHaveTextContent(periodLabel(last, 'ru', ''))
    await user.click(screen.getByTestId('period-next'))
    expect(trigger).toHaveTextContent(periodLabel(thisMonth(now), 'ru', ''))
    expect(screen.getByTestId('period-next')).toBeDisabled()
    trigger.focus()
    await user.keyboard('{ArrowLeft}')
    expect(trigger).toHaveTextContent(periodLabel(last, 'ru', ''))
    expect(screen.getByRole('group', { name: 'Период' })).toBeInTheDocument()
  })

  it('opens a dialog with presets and a month grid; Esc closes it and returns focus', async () => {
    const onChange = vi.fn()
    const { user } = wrap(<Period initial={thisMonth(now)} onChange={onChange} />)
    const trigger = screen.getByTestId('period-picker')
    trigger.focus()
    await user.keyboard('{ArrowDown}')
    const dialog = screen.getByRole('dialog', { name: 'Выбор периода' })
    expect(within(dialog).getByTestId('period-preset-thisMonth')).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    // Months after the current one are disabled.
    if (now.getMonth() < 11) {
      const y = now.getFullYear()
      const m = String(now.getMonth() + 2).padStart(2, '0')
      expect(within(dialog).getByTestId(`period-month-${y}-${m}`)).toBeDisabled()
    }
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(trigger).toHaveFocus()

    await user.click(trigger)
    await user.click(screen.getByTestId('period-preset-lastYear'))
    expect(onChange).toHaveBeenLastCalledWith({ kind: 'year', year: now.getFullYear() - 1 })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('picks a year in year granularity', async () => {
    const onChange = vi.fn()
    const { user } = wrap(
      <PeriodPicker
        value={{ kind: 'year', year: now.getFullYear() }}
        granularity="year"
        presets={['thisYear', 'lastYear']}
        onChange={onChange}
      />,
    )
    await user.click(screen.getByTestId('period-picker'))
    await user.click(screen.getByTestId(`period-year-${now.getFullYear() - 2}`))
    expect(onChange).toHaveBeenCalledWith({ kind: 'year', year: now.getFullYear() - 2 })
  })
})

function Bar({ onSearch }: { onSearch: (q: string) => void }) {
  const [acc, setAcc] = useState<string | undefined>()
  return (
    <FilterBar
      label="Фильтры"
      testId="bar"
      activeCount={acc ? 1 : 0}
      onReset={() => setAcc(undefined)}
    >
      <FilterSearch value="" onChange={onSearch} placeholder="Поиск" testId="q" />
      <FilterChip
        label="Счёт"
        valueLabel={acc ? `Счёт: ${acc}` : undefined}
        testId="chip"
        onClear={() => setAcc(undefined)}
      >
        {(close) => (
          <OptionList
            options={[
              { value: 'a', label: 'Alpha' },
              { value: 'b', label: 'Beta', hint: 'B' },
            ]}
            value={acc}
            anyLabel="все"
            searchable
            onPick={(v) => {
              setAcc(v)
              close()
            }}
          />
        )}
      </FilterChip>
    </FilterBar>
  )
}

describe('FilterBar', () => {
  it('debounces search, turns a chip active with its own × and resets', async () => {
    const onSearch = vi.fn()
    const { user } = wrap(<Bar onSearch={onSearch} />)
    await user.type(screen.getByTestId('q'), 'rewe')
    expect(onSearch).not.toHaveBeenCalled()
    await waitFor(() => expect(onSearch).toHaveBeenCalledWith('rewe'))
    expect(onSearch).toHaveBeenCalledTimes(1)

    expect(screen.queryByTestId('filters-reset')).toBeNull()
    await user.click(screen.getByTestId('chip'))
    // Search inside the popover, ↓ moves into the list, Enter picks.
    await user.keyboard('bet')
    await user.keyboard('{ArrowDown}{Enter}')
    expect(screen.getByTestId('chip')).toHaveTextContent('Счёт: b')
    expect(screen.getByTestId('chip')).toHaveFocus()
    await user.click(screen.getByRole('button', { name: 'Убрать фильтр: Счёт' }))
    expect(screen.getByTestId('chip')).toHaveTextContent('Счёт')
    expect(screen.queryByTestId('chip-clear')).toBeNull()

    await user.click(screen.getByTestId('chip'))
    await user.click(screen.getByTestId('option-a'))
    await user.click(screen.getByTestId('filters-reset'))
    expect(screen.queryByTestId('chip-clear')).toBeNull()
  })

  it('closes a popover on an outside press', async () => {
    const { user } = wrap(
      <>
        <Bar onSearch={() => {}} />
        <button type="button">outside</button>
      </>,
    )
    await user.click(screen.getByTestId('chip'))
    expect(screen.getByRole('dialog', { name: 'Счёт' })).toBeInTheDocument()
    await user.click(screen.getByText('outside'))
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

function Host({ mode }: { mode: 'auto' | 'overlay' }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="app">
      <button type="button" id="row" onClick={() => setOpen(true)}>
        row
      </button>
      <Drawer
        open={open}
        mode={mode}
        onClose={() => setOpen(false)}
        labelledBy="d-title"
        testId="drawer"
        closeTestId="drawer-close"
        returnFocusTo={() => document.getElementById('row')}
      >
        <h2 id="d-title">Детали</h2>
        <FilterChip label="Вложенный" testId="inner" onClear={() => {}}>
          <button type="button">inner option</button>
        </FilterChip>
        <button type="button">last</button>
      </Drawer>
    </div>
  )
}

// Two filters behind «Фильтры» (TxFilterBar's narrow row).
function Filters() {
  const [account, setAccount] = useState<string | undefined>()
  const [tag, setTag] = useState<string | undefined>('35a')
  const list =
    (set: (v: string | undefined) => void, value: string | undefined, prefix: string) =>
    (done: () => void) => (
      <OptionList
        options={[
          { value: 'dkb', label: 'Musterbank Giro' },
          { value: '35a', label: '§35a' },
        ]}
        value={value}
        anyLabel="любой"
        testIdPrefix={prefix}
        onPick={(v) => {
          set(v)
          done()
        }}
      />
    )
  return (
    <FilterMenu
      testId="more"
      onClear={() => {
        setAccount(undefined)
        setTag(undefined)
      }}
      items={[
        {
          id: 'account',
          label: 'Счёт',
          value: account === 'dkb' ? 'Musterbank Giro' : undefined,
          anyLabel: 'все счета',
          render: list(setAccount, account, 'acc'),
        },
        {
          id: 'tag',
          label: 'Тег',
          value: tag ? '§35a' : undefined,
          anyLabel: 'любой тег',
          render: list(setTag, tag, 'tag'),
        },
      ]}
    />
  )
}

describe('FilterMenu', () => {
  it('lists the filters with their values, opens one, picks, counts and clears', async () => {
    const { user } = wrap(<Filters />)
    const trigger = screen.getByTestId('more')
    expect(trigger).toHaveTextContent('Фильтры · 1')
    await user.click(trigger)
    expect(screen.getByTestId('more-account')).toHaveTextContent('Счётвсе счета')
    expect(screen.getByTestId('more-tag')).toHaveTextContent('Тег§35a')
    await user.click(screen.getByTestId('more-account'))
    // The filter's options, with «←» back to the list (focus returns to the filter left).
    await user.click(screen.getByTestId('more-back'))
    expect(screen.getByTestId('more-account')).toHaveFocus()
    await user.click(screen.getByTestId('more-account'))
    await user.click(screen.getByTestId('acc-dkb'))
    expect(screen.queryByTestId('acc-dkb')).toBeNull()
    expect(trigger).toHaveTextContent('Фильтры · 2')
    // Opened again, it starts from the list.
    await user.click(trigger)
    expect(screen.getByTestId('more-account')).toHaveTextContent('Musterbank Giro')
    await user.keyboard('{Escape}')
    await user.click(screen.getByTestId('more-clear'))
    expect(trigger).toHaveTextContent(/^Фильтры▾$/)
    expect(screen.queryByTestId('more-clear')).toBeNull()
  })
})

describe('Drawer', () => {
  it('is a modal overlay: focus moves in, Tab is trapped, Esc closes and returns focus', async () => {
    const { user } = wrap(<Host mode="overlay" />)
    expect(screen.queryByTestId('drawer')).toBeNull()
    await user.click(screen.getByText('row'))
    const drawer = screen.getByRole('dialog', { name: 'Детали' })
    expect(drawer).toHaveAttribute('aria-modal', 'true')
    expect(drawer).toHaveFocus()
    expect(document.body.style.overflow).toBe('hidden')

    screen.getByText('last').focus()
    await user.tab()
    expect(screen.getByTestId('drawer-close')).toHaveFocus()

    // An open popover takes Esc first.
    await user.click(screen.getByTestId('inner'))
    expect(screen.getByText('inner option')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(screen.queryByText('inner option')).toBeNull()
    expect(screen.getByTestId('drawer')).toBeInTheDocument()

    await user.keyboard('{Escape}')
    expect(screen.queryByTestId('drawer')).toBeNull()
    expect(screen.getByText('row')).toHaveFocus()
    expect(document.body.style.overflow).toBe('')
  })

  it('docks beside the page on wide screens without trapping focus', async () => {
    const width = window.innerWidth
    window.innerWidth = 1440
    try {
      const { user, container } = wrap(<Host mode="auto" />)
      await user.click(screen.getByText('row'))
      const drawer = screen.getByTestId('drawer')
      expect(drawer).toHaveAttribute('aria-modal', 'false')
      expect(drawer).toHaveAttribute('data-mode', 'docked')
      expect(container.querySelector('.app')).toHaveAttribute('data-drawer', 'docked')
      await user.click(screen.getByTestId('drawer-close'))
      expect(container.querySelector('.app')).not.toHaveAttribute('data-drawer')
    } finally {
      window.innerWidth = width
    }
  })
})

// A record's «История» opens as a second drawer over its detail view (§9.55).
function Stacked() {
  const [outer, setOuter] = useState(true)
  const [inner, setInner] = useState(false)
  return (
    <div className="app">
      <Drawer open={outer} onClose={() => setOuter(false)} labelledBy="o-title" testId="outer">
        <h2 id="o-title">Запись</h2>
        <button type="button" id="hist" onClick={() => setInner(true)}>
          история
        </button>
      </Drawer>
      <Drawer
        open={inner}
        onClose={() => setInner(false)}
        labelledBy="i-title"
        width={480}
        testId="inner"
        closeTestId="inner-close"
        returnFocusTo={() => document.getElementById('hist')}
      >
        <h2 id="i-title">История</h2>
      </Drawer>
    </div>
  )
}

describe('Drawer over a drawer', () => {
  it('closes only the top one with Esc and hands the docked layout back to the one below', async () => {
    const width = window.innerWidth
    window.innerWidth = 1440
    try {
      const { user, container } = wrap(<Stacked />)
      const app = container.querySelector('.app') as HTMLElement
      expect(app.style.getPropertyValue('--drawer-w')).toBe('420px')
      await user.click(screen.getByText('история'))
      expect(screen.getByTestId('inner')).toBeInTheDocument()
      expect(app.style.getPropertyValue('--drawer-w')).toBe('480px')
      await user.keyboard('{Escape}')
      expect(screen.queryByTestId('inner')).toBeNull()
      expect(screen.getByTestId('outer')).toBeInTheDocument()
      expect(app).toHaveAttribute('data-drawer', 'docked')
      expect(app.style.getPropertyValue('--drawer-w')).toBe('420px')
      expect(screen.getByText('история')).toHaveFocus()
      await user.keyboard('{Escape}')
      expect(screen.queryByTestId('outer')).toBeNull()
      expect(app).not.toHaveAttribute('data-drawer')
    } finally {
      window.innerWidth = width
    }
  })
})

describe('Drawer on resize', () => {
  it('keeps focus inside when a resize switches it between docked and overlay', async () => {
    const width = window.innerWidth
    try {
      window.innerWidth = 1024
      const { user } = wrap(<Host mode="auto" />)
      await user.click(screen.getByText('row'))
      screen.getByText('last').focus()
      act(() => {
        window.innerWidth = 1440
        window.dispatchEvent(new Event('resize'))
      })
      expect(screen.getByTestId('drawer')).toHaveAttribute('data-mode', 'docked')
      expect(screen.getByText('last')).toHaveFocus()
      act(() => {
        window.innerWidth = 1000
        window.dispatchEvent(new Event('resize'))
      })
      expect(screen.getByTestId('drawer')).toHaveAttribute('data-mode', 'overlay')
      expect(screen.getByText('last')).toHaveFocus()
    } finally {
      window.innerWidth = width
    }
  })
})

describe('Popover as a phone sheet', () => {
  it('has a title row whose close button is not the first focus', async () => {
    const { user } = wrap(
      <FilterChip label="Счёт" testId="chip" onClear={() => {}}>
        <button type="button">первый вариант</button>
      </FilterChip>,
    )
    await user.click(screen.getByTestId('chip'))
    const dialog = screen.getByRole('dialog', { name: 'Счёт' })
    expect(within(dialog).getByText('Счёт')).toBeInTheDocument()
    expect(screen.getByText('первый вариант')).toHaveFocus()
    await user.click(within(dialog).getByRole('button', { name: 'Закрыть' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByTestId('chip')).toHaveFocus()
  })
})

describe('Menu and TabBar', () => {
  it('opens a menu, moves with arrows and typeahead, runs an item', async () => {
    const onSync = vi.fn()
    const { user } = wrap(
      <Menu
        label="Добавить данные"
        buttonText="Добавить данные"
        testId="menu"
        items={[
          { id: 'sync', label: 'Синхронизировать', onSelect: onSync, testId: 'm-sync' },
          { id: 'off', label: 'Недоступно', disabled: true, disabledReason: 'нет счетов' },
          { id: 'imp', label: 'Импорт', href: '/money/accounts#import', testId: 'm-imp' },
        ]}
      />,
    )
    await user.click(screen.getByTestId('menu'))
    const menu = screen.getByRole('menu', { name: 'Добавить данные' })
    expect(screen.getByTestId('m-sync')).toHaveFocus()
    await user.keyboard('{ArrowDown}')
    expect(screen.getByTestId('m-imp')).toHaveFocus()
    await user.keyboard('с')
    expect(screen.getByTestId('m-sync')).toHaveFocus()
    expect(menu).toHaveTextContent('нет счетов')
    await user.keyboard('{Enter}')
    expect(onSync).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('renders tabs as links with counts', () => {
    wrap(
      <TabBar
        label="Разделы"
        items={[
          { to: '/', label: 'Транзакции', end: true, testId: 't1' },
          { to: '/review', label: 'Проверка', count: 256, countTone: 'amber', testId: 't2' },
        ]}
      />,
    )
    expect(screen.getByRole('navigation', { name: 'Разделы' })).toBeInTheDocument()
    expect(screen.getByTestId('t1')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByTestId('t2')).toHaveTextContent('Проверка256')
  })
})
