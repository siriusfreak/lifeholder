import { act, screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import {
  IdentityService,
  identityDefaults,
  setTestHistoryStart,
  testMe,
} from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { SECTIONS } from './sections.ts'

setupMswServer()

// The kit date field of «Загружать данные начиная с»: its day, month and year segments.
function dateOf(row: HTMLElement): string {
  const [d, m, y] = within(row)
    .getAllByRole('spinbutton')
    .map((x) => x.getAttribute('aria-valuenow') ?? '')
  return `${y}-${m?.padStart(2, '0')}-${d?.padStart(2, '0')}`
}

async function typeDate(user: UserEvent, row: HTMLElement, ddmmyyyy: string) {
  const [day] = within(row).getAllByRole('spinbutton')
  await user.click(day as HTMLElement)
  await user.keyboard(ddmmyyyy)
}

describe('SettingsPage', () => {
  it('lists its sections in a table of contents, each with an anchor', async () => {
    renderApp({ path: '/system/settings' })
    const toc = await screen.findByTestId('settings-toc')
    for (const id of SECTIONS) {
      const link = within(toc).getByTestId(`settings-toc-${id}`)
      expect(link).toHaveAttribute('href', `/system/settings?section=${id}`)
      expect(document.getElementById(id)).toBe(screen.getByTestId(`settings-section-${id}`))
    }
    expect(within(toc).getByTestId('settings-toc-profile')).toHaveTextContent('Профиль и вход')
    // Theme and language are not here any more: only in the profile menu.
    expect(within(toc).getByTestId('settings-toc-note')).toHaveTextContent(
      'Тема и язык — в меню профиля.',
    )
    expect(screen.queryByTestId('settings-theme')).toBeNull()
    expect(screen.queryByTestId('settings-lang-switch')).toBeNull()
    // Redaction lives in «Что видели модели», the tokens in «Система → Агенты».
    expect(screen.queryByTestId('redaction-card')).toBeNull()
    expect(screen.queryByTestId('mcp-card')).toBeNull()
  })

  it('opens a section from its deep link (?section= and #anchor) and marks it in the TOC', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = scrolled
    const { user, router } = renderApp({ path: '/system/settings?section=notifications' })
    const toc = await screen.findByTestId('settings-toc')
    await waitFor(() =>
      expect(within(toc).getByTestId('settings-toc-notifications')).toHaveAttribute(
        'aria-current',
        'true',
      ),
    )
    expect(screen.getByTestId('settings-page')).toHaveAttribute('data-current', 'notifications')
    await waitFor(() => expect(scrolled).toHaveBeenCalled())

    await user.click(within(toc).getByTestId('settings-toc-household'))
    await waitFor(() => expect(router.state.location.search).toBe('?section=household'))
    expect(within(toc).getByTestId('settings-toc-household')).toHaveAttribute(
      'aria-current',
      'true',
    )
  })

  it('keeps a deep link’s section at the top while the sections above load, until the person scrolls', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = scrolled
    const resized: (() => void)[] = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(cb: () => void) {
          resized.push(cb)
        }
        observe() {}
        disconnect() {
          resized.length = 0
        }
      },
    )
    try {
      renderApp({ path: '/system/settings?section=data' })
      await waitFor(() => expect(scrolled).toHaveBeenCalled())
      const target = scrolled.mock.contexts[0] as HTMLElement
      expect(target.id).toBe('data')
      // A card above loads and pushes the sections down: the section is brought back.
      const before = scrolled.mock.calls.length
      act(() => {
        for (const cb of resized) cb()
      })
      expect(scrolled.mock.calls.length).toBe(before + 1)
      // The person scrolls: the page is theirs.
      act(() => {
        window.dispatchEvent(new Event('wheel'))
      })
      act(() => {
        for (const cb of resized) cb()
      })
      expect(scrolled.mock.calls.length).toBe(before + 1)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('takes an old #anchor link of /settings to its section', async () => {
    renderApp({ path: '/settings#household' })
    expect(await screen.findByTestId('settings-page')).toHaveAttribute('data-current', 'household')
  })

  it('sends a section that moved to its page in «Система»', async () => {
    const { router } = renderApp({ path: '/system/settings#mcp' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/system/agents'))
    expect(await screen.findByTestId('system-agents')).toBeInTheDocument()
  })

  it('shows the profile and the household from the signed-in member', async () => {
    renderApp({ path: '/system/settings' })
    const profile = await screen.findByTestId('settings-section-profile')
    await waitFor(() => expect(profile).toHaveTextContent('Вера'))
    expect(profile).toHaveTextContent('owner@example.test')
    const members = await screen.findAllByTestId('settings-household-member')
    expect(members.map((m) => m.textContent)).toEqual([
      'ВВера (вы)владелец',
      'ООлегучастник · видит общие записи',
    ])
  })

  it('stores the LLM fallback opt-in on the user', async () => {
    const patched: (boolean | undefined)[] = []
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        updateMe: (req) => {
          patched.push(req.llmFallbackPrivate)
          return { me: { ...testMe, llmFallbackPrivate: true } }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings', transport })
    const opt = await screen.findByTestId('settings-llm-fallback')
    const toggle = within(opt).getByRole('switch')
    await waitFor(() => expect(toggle).toBeEnabled())
    // The copy says plainly where mail goes when the switch is on.
    expect(opt).toHaveTextContent(
      /второй провайдер языковой модели|second language-model provider/i,
    )
    expect(opt).toHaveTextContent(
      /почту сначала сортирует второй провайдер|mail is sorted first by/i,
    )
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    await waitFor(() => expect(toggle).toBeChecked())
    expect(patched).toEqual([true])
  })

  it('says which carriers are tracked through an API', async () => {
    renderApp({ path: '/system/settings' })
    const row = await screen.findByTestId('settings-parcels')
    await waitFor(() => expect(row).toHaveTextContent('через API: DHL'))
    expect(row).toHaveTextContent('по письмам: Hermes')
  })

  it('assembles the connection cards, each linking its health to «Источники»', async () => {
    renderApp({ path: '/system/settings' })
    for (const id of [
      'settings-connections',
      'settings-datev',
      'google-card',
      'drive-settings',
      'calendar-settings',
      'bank-settings',
      'settings-brokers',
    ]) {
      expect(await screen.findByTestId(id)).toBeInTheDocument()
    }
    expect(screen.getByTestId('settings-to-agents')).toHaveAttribute('href', '/system/agents')
    expect(screen.getByTestId('settings-to-llmlog')).toHaveAttribute('href', '/system/llm-log')
    expect(screen.getByTestId('settings-to-export')).toHaveAttribute('href', '/system/export')
  })

  it('changes the household "load data since" date and says that moving it earlier catches up', async () => {
    const patched: (string | undefined)[] = []
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        updateHousehold: (req) => {
          patched.push(req.historyStart)
          setTestHistoryStart(req.historyStart ?? '')
          return identityDefaults.getMe()
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings?section=household', transport })
    const row = await screen.findByTestId('settings-history-start')
    expect(row).toHaveTextContent('Загружать данные начиная с')
    expect(row).toHaveTextContent(
      'Почта и банки загружаются только с этой даты. Более ранние данные, уже загруженные, не удаляются.',
    )
    const save = within(row).getByTestId('settings-history-start-save')
    await waitFor(() => expect(dateOf(row)).toBe('2025-01-01'))
    // Nothing to save until the date changes.
    expect(save).toBeDisabled()

    await typeDate(user, row, '01062024')
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    await waitFor(() => expect(patched).toEqual(['2024-06-01']))
    expect(await within(row).findByRole('status')).toHaveTextContent('догружают')
    expect(dateOf(row)).toBe('2024-06-01')
    await waitFor(() => expect(save).toBeDisabled())

    // Later: saved, but no catch-up.
    await typeDate(user, row, '01032025')
    await user.click(save)
    await waitFor(() => expect(patched).toHaveLength(2))
    await waitFor(() => expect(dateOf(row)).toBe('2025-03-01'))
    expect(within(row).queryByRole('status')).toBeNull()

    // A date before 2000 cannot be saved.
    await typeDate(user, row, '31121999')
    await waitFor(() => expect(save).toBeDisabled())
  })

  it('shows a rejected date as an error', async () => {
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        updateHousehold: () => {
          throw rpcError(AppError.INVALID, 'invalid', {
            violations: { history_start: 'lifeholder.iso_date' },
          })
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings', transport })
    const row = await screen.findByTestId('settings-history-start')
    await waitFor(() => expect(dateOf(row)).toBe('2025-01-01'))
    await typeDate(user, row, '01012024')
    await user.click(within(row).getByTestId('settings-history-start-save'))
    expect(await within(row).findByRole('alert')).toBeInTheDocument()
  })

  it('refreshes the date when the partner changes it (identity.household_updated)', async () => {
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/system/settings', createEventSource: factory })
    const row = await screen.findByTestId('settings-history-start')
    await waitFor(() => expect(dateOf(row)).toBe('2025-01-01'))
    setTestHistoryStart('2023-09-01')
    act(() => {
      instances[0]?.open()
      instances[0]?.emit('notice', {
        kind: 'identity.household_updated',
        subject_kind: 'household',
        subject_id: testMe.household?.id,
      })
    })
    await waitFor(() => expect(dateOf(row)).toBe('2023-09-01'))
  })

  it('reads in English', async () => {
    renderApp({ path: '/system/settings', locale: 'en' })
    const toc = await screen.findByTestId('settings-toc')
    expect(within(toc).getByTestId('settings-toc-connections')).toHaveTextContent('Connections')
    expect(within(toc).getByTestId('settings-toc-note')).toHaveTextContent(
      'Theme and language are in the profile menu.',
    )
  })
})
