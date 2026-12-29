import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { defineModule } from '../../app/module.ts'
import { type InviteMemberRequest, Role } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { IdentityService, testMe } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { modules } from '../registry.ts'
import { InviteMember, inviteMessages } from './InviteMember.tsx'

setupMswServer()

// A test module that shows the card alone (Settings mounts it through the settings slot).
const cardModule = defineModule({
  id: 'invitecard',
  messages: inviteMessages,
  navLabelKey: 'invite.title',
  icon: 'shield',
  hub: 'papers',
  order: 99,
  path: '/invite-card',
  scope: 'household',
  routes: [{ path: 'invite-card', Component: InviteMember }],
  eventKinds: {},
})

describe('InviteMember', () => {
  it('invites as the owner: a household with another member gets a plan and the link once', async () => {
    const sent: InviteMemberRequest[] = []
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        getMe: () => ({ me: { ...testMe, role: Role.OWNER } }),
        listInvites: () => ({
          invites: [
            { id: 'i1', email: 'ira@example.org', status: 'accepted' },
            { id: 'i2', email: 'eva@example.org', status: 'open' },
          ],
          pending: [{ planId: 'p0', email: 'Max <max@example.org>' }],
        }),
        inviteMember: (req) => {
          sent.push(req)
          return { planId: 'p1', approvalsNeeded: 1, token: 'tok123' }
        },
        revokeInvite: () => ({}),
      }),
    )
    const { user } = renderApp({
      modules: [...modules, cardModule],
      path: '/invite-card',
      transport,
    })
    const card = await screen.findByTestId('invite-member')
    const list = await within(card).findByTestId('invite-list')
    expect(list).toHaveTextContent('Max <max@example.org>: ждёт подтверждения')
    expect(list).toHaveTextContent('ira@example.org: принято')
    expect(within(list).getByTestId('invite-revoke-i2')).toBeInTheDocument()
    expect(within(list).queryByTestId('invite-revoke-i1')).toBeNull()
    await user.type(within(card).getByRole('textbox', { name: /Адрес/ }), 'dora@example.org')
    await user.click(within(card).getByTestId('invite-send'))
    const result = await within(card).findByTestId('invite-result')
    expect(result).toHaveTextContent('ждёт подтверждения других участников (1)')
    expect(within(result).getByTestId('invite-link')).toHaveTextContent('/invite/tok123')
    await waitFor(() => expect(sent.map((r) => r.email)).toEqual(['dora@example.org']))
  })

  it('shows a member without the owner role no form', async () => {
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        getMe: () => ({ me: { ...testMe, role: Role.MEMBER } }),
        listInvites: () => ({ invites: [], pending: [] }),
      }),
    )
    renderApp({ modules: [...modules, cardModule], path: '/invite-card', transport })
    const card = await screen.findByTestId('invite-member')
    expect(card).toHaveTextContent('Приглашать может участник с ролью владельца.')
    expect(within(card).queryByTestId('invite-send')).toBeNull()
  })
})
