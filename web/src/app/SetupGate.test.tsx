import { create } from '@bufbuild/protobuf'
import { Code, ConnectError, type ServiceImpl } from '@connectrpc/connect'
import { TransportProvider } from '@connectrpc/connect-query'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import {
  type CompleteSetupRequest,
  IdentityService,
  type Setup,
  SetupSchema,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { I18nProvider } from '../i18n/I18nProvider.tsx'
import { identityDefaults, testMe } from '../test/identity.ts'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { createTestTransport } from '../test/transport.ts'
import { KitRoot } from '../ui/kit/KitRoot.tsx'
import SetupForm from './SetupForm.tsx'

setupMswServer()

// The first-run setup (ADR 0004 §4): only a pending setup the caller chooses replaces the shell; the owner's
// existing installation (never pending), a member who does not choose and a server without the call keep it.

const packs = [
  { id: 'de', country: 'DE', region: 'DE-BE', timezone: 'Europe/Berlin', currency: 'EUR' },
  { id: 'nl', country: 'NL', region: 'NL', timezone: 'Europe/Amsterdam', currency: 'EUR' },
]

function pending(extra: { canComplete?: boolean } = {}): Setup {
  return create(SetupSchema, {
    pending: true,
    canComplete: true,
    packs,
    enabledPacks: ['de'],
    restarts: true,
    country: 'DE',
    timezone: 'Europe/Berlin',
    currency: 'EUR',
    ...extra,
  })
}

function transportWith(impl: Partial<ServiceImpl<typeof IdentityService>>) {
  return createTestTransport((router) =>
    router.service(IdentityService, { ...identityDefaults, ...impl }),
  )
}

describe('the setup gate', () => {
  it('shows the shell when nothing is pending', async () => {
    renderApp({ transport: transportWith({ getSetup: () => ({ setup: create(SetupSchema) }) }) })
    expect(await screen.findByTestId('app-root')).toBeInTheDocument()
    expect(screen.queryByTestId('setup-form')).toBeNull()
  })

  it('shows the shell when the server has no setup call', async () => {
    renderApp({ transport: createTestTransport() })
    expect(await screen.findByTestId('app-root')).toBeInTheDocument()
    expect(screen.queryByTestId('setup-form')).toBeNull()
  })

  it('shows the shell to a member who does not choose', async () => {
    renderApp({
      transport: transportWith({ getSetup: () => ({ setup: pending({ canComplete: false }) }) }),
    })
    expect(await screen.findByTestId('app-root')).toBeInTheDocument()
    expect(screen.queryByTestId('setup-form')).toBeNull()
  })

  it('replaces the shell for the owner, and gives it back after a choice that keeps the running pack', async () => {
    let state = pending()
    const sent: CompleteSetupRequest[] = []
    const { user } = renderApp({
      locale: 'en',
      transport: transportWith({
        getSetup: () => ({ setup: state }),
        completeSetup: (req) => {
          sent.push(req)
          state = create(SetupSchema)
          return { setup: state, me: testMe, restartNeeded: false, restarting: false }
        },
      }),
    })
    expect(await screen.findByTestId('setup-form')).toBeInTheDocument()
    expect(screen.queryByTestId('app-root')).toBeNull()
    expect(screen.getByTestId('setup-pack-de')).toBeChecked()
    await user.click(screen.getByTestId('setup-submit'))
    expect(await screen.findByTestId('app-root')).toBeInTheDocument()
    expect(sent).toHaveLength(1)
    expect(sent[0]?.pack).toBe('de')
  })
})

function renderForm(setup: Setup, impl: Partial<ServiceImpl<typeof IdentityService>>) {
  const reload = vi.fn()
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={queryClient}>
      <TransportProvider transport={transportWith(impl)}>
        <I18nProvider initialLocale="en">
          <MemoryRouter>
            <KitRoot>
              <SetupForm setup={setup} reload={reload} pollMs={10} />
            </KitRoot>
          </MemoryRouter>
        </I18nProvider>
      </TransportProvider>
    </QueryClientProvider>,
  )
  return { reload, user: userEvent.setup() }
}

describe('the setup form', () => {
  it('chooses another pack and reloads once the restarted server runs it', async () => {
    const sent: CompleteSetupRequest[] = []
    let running: string[] | null = ['de']
    const { reload, user } = renderForm(pending(), {
      getMe: () => {
        if (running === null) throw new ConnectError('restarting', Code.Unavailable)
        return { me: { ...testMe, packs: running } }
      },
      completeSetup: (req) => {
        sent.push(req)
        return { setup: create(SetupSchema), me: testMe, restartNeeded: true, restarting: true }
      },
    })
    await user.click(screen.getByTestId('setup-pack-nl'))
    await user.click(screen.getByTestId('setup-submit'))
    expect(await screen.findByTestId('setup-waiting')).toHaveTextContent('restarting')
    expect(sent[0]?.pack).toBe('nl')
    // The old process still answers with its packs while it drains.
    await new Promise((r) => setTimeout(r, 50))
    expect(reload).not.toHaveBeenCalled()
    running = null
    await new Promise((r) => setTimeout(r, 50))
    running = ['nl']
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
  })

  it('does not take the draining process for the new one when it already answers the chosen packs', async () => {
    // No country pack for a country no running pack serves: the old process answers no packs too.
    let running: string[] | null = []
    const { reload, user } = renderForm(pending(), {
      getMe: () => {
        if (running === null) throw new ConnectError('restarting', Code.Unavailable)
        return { me: { ...testMe, packs: running } }
      },
      completeSetup: () => ({
        setup: create(SetupSchema),
        me: testMe,
        restartNeeded: true,
        restarting: true,
      }),
    })
    await user.click(screen.getByTestId('setup-pack-none'))
    await user.type(screen.getByLabelText(/Country code/), 'fr')
    const zone = screen.getByLabelText(/Time zone/)
    await user.clear(zone)
    await user.type(zone, 'Europe/Paris')
    await user.click(screen.getByTestId('setup-submit'))
    expect(await screen.findByTestId('setup-waiting')).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 50))
    expect(reload).not.toHaveBeenCalled()
    running = null
    await new Promise((r) => setTimeout(r, 50))
    running = []
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
  })

  it('sends no country pack with the country, zone and currency', async () => {
    const sent: CompleteSetupRequest[] = []
    const { user } = renderForm(pending(), {
      completeSetup: (req) => {
        sent.push(req)
        return { setup: create(SetupSchema), me: testMe, restartNeeded: true, restarting: false }
      },
    })
    await user.click(screen.getByTestId('setup-pack-none'))
    const country = screen.getByLabelText(/Country code/)
    await user.type(country, 'fr')
    const zone = screen.getByLabelText(/Time zone/)
    await user.clear(zone)
    await user.type(zone, 'Europe/Paris')
    await user.click(screen.getByTestId('setup-submit'))
    // Without the restart hook the operator restarts the server.
    expect(await screen.findByTestId('setup-waiting')).toHaveTextContent('restart it')
    expect(screen.getByTestId('setup-reload')).toBeInTheDocument()
    expect(sent[0]).toMatchObject({
      pack: '',
      country: 'FR',
      timezone: 'Europe/Paris',
      currency: 'EUR',
    })
  })
})
