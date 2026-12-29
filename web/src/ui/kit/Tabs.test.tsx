import { screen, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { SectionTabs, scrollToCurrent } from './SectionTabs.tsx'
import { TabPanel, Tabs } from './Tabs.tsx'
import { renderKit } from './testing.tsx'

function T() {
  const [k, setK] = useState('details')
  return (
    <Tabs
      label="Запись"
      selectedKey={k}
      onSelectionChange={setK}
      items={[
        { id: 'details', label: 'Детали' },
        { id: 'history', label: 'История', count: 3 },
        { id: 'files', label: 'Файлы', isDisabled: true },
      ]}
    >
      <TabPanel id="details">Поля записи</TabPanel>
      <TabPanel id="history">Три изменения</TabPanel>
      <TabPanel id="files">Нет</TabPanel>
    </Tabs>
  )
}

describe('Tabs', () => {
  it('a tablist: arrows select, Tab goes to the panel, counts stay in the name', async () => {
    const { user } = renderKit(<T />)
    const list = screen.getByRole('tablist', { name: 'Запись' })
    const tabs = within(list).getAllByRole('tab')
    expect(tabs.map((t) => t.textContent)).toEqual(['Детали', 'История3', 'Файлы'])
    expect(tabs[0]).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveTextContent('Поля записи')
    await user.tab()
    expect(tabs[0]).toHaveFocus()
    await user.keyboard('{ArrowRight}')
    expect(tabs[1]).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel', { name: /История/ })).toHaveTextContent('Три изменения')
    // The disabled tab is skipped, wrapping round.
    await user.keyboard('{ArrowRight}')
    expect(tabs[0]).toHaveFocus()
    await user.keyboard('{ArrowRight}')
    await user.tab()
    expect(screen.getByRole('tabpanel')).toHaveFocus()
  })
})

describe('SectionTabs', () => {
  it('is a nav of links with the current section marked', async () => {
    const { user } = renderKit(
      <SectionTabs
        label="Деньги"
        items={[
          { id: 'tx', label: 'Транзакции', to: '/money', end: true },
          { id: 'rules', label: 'Правила', to: '/money/rules', count: 2, attn: true },
        ]}
      />,
      { path: '/money' },
    )
    const nav = screen.getByRole('navigation', { name: 'Деньги' })
    expect(within(nav).getByRole('link', { name: 'Транзакции' })).toHaveAttribute(
      'aria-current',
      'page',
    )
    await user.click(within(nav).getByRole('link', { name: 'Правила2' }))
    expect(screen.getByTestId('location')).toHaveTextContent('/money/rules')
    expect(within(nav).getByRole('link', { name: 'Правила2' })).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(within(nav).getByRole('link', { name: 'Транзакции' })).not.toHaveAttribute(
      'aria-current',
    )
  })

  it('marks the section the caller names current, whatever the link path', () => {
    renderKit(
      <SectionTabs
        label="Деньги"
        items={[
          { id: 'tx', label: 'Транзакции', to: '/money', current: false },
          { id: 'an', label: 'Анализ', to: '/money/analysis', current: true, count: '50+' },
        ]}
      />,
      { path: '/money/analysis/fees' },
    )
    const nav = screen.getByRole('navigation', { name: 'Деньги' })
    expect(within(nav).getByRole('link', { name: 'Транзакции' })).not.toHaveAttribute(
      'aria-current',
    )
    expect(within(nav).getByRole('link', { name: /Анализ/ })).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(within(nav).getByRole('link', { name: /Анализ/ })).toHaveTextContent('Анализ50+')
  })

  // jsdom lays nothing out: fake the strip's and the tabs' boxes.
  it('scrolls the strip, not the page, so the current tab is in view', () => {
    const strip = document.createElement('div')
    const tabs = [0, 1, 2, 3].map((i) => {
      const a = document.createElement('a')
      if (i === 3) a.setAttribute('aria-current', 'page')
      a.getBoundingClientRect = () => ({ left: i * 100, right: i * 100 + 90, width: 90 }) as DOMRect
      strip.append(a)
      return a
    })
    strip.getBoundingClientRect = () => ({ left: 0, right: 200, width: 200 }) as DOMRect
    scrollToCurrent(strip)
    // The fourth tab (300–390) centred in a 200px strip.
    expect(strip.scrollLeft).toBe(245)
    tabs[3]?.removeAttribute('aria-current')
    tabs[1]?.setAttribute('aria-current', 'page')
    strip.scrollLeft = 7
    scrollToCurrent(strip)
    // Already in view: left alone.
    expect(strip.scrollLeft).toBe(7)
  })
})
