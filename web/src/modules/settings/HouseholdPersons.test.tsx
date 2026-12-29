import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  HouseholdSchema,
  type Me,
  MeSchema,
  type PersonSchema,
  type UpdateHouseholdRequest,
} from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { IdentityService, setTestMe, testMe, testSpouseId } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const VERA = 'a0000000-0000-4000-8000-000000000001'
const OLEG = 'a0000000-0000-4000-8000-000000000002'
const REL = 'b0000000-0000-4000-8000-000000000001'

// testMe's couple with their persons and the migrated marriage, confirmed or not, and more persons.
// The household is created as a message of its own: spreading testMe's would keep its type, and
// create() would take the plain persons as they are.
function meWith(
  confirmed: boolean,
  kind = 'married',
  more: MessageInitShape<typeof PersonSchema>[] = [],
  validFrom?: string,
): Me {
  const h = testMe.household
  return create(MeSchema, {
    ...testMe,
    household: create(HouseholdSchema, {
      id: h?.id ?? '',
      name: h?.name ?? '',
      historyStart: h?.historyStart ?? '',
      members: h?.members ?? [],
      persons: [
        {
          id: VERA,
          userId: testMe.id,
          kind: 'adult',
          displayName: 'Вера',
          relationships: [
            {
              id: REL,
              kind,
              personId: VERA,
              otherPersonId: OLEG,
              source: 'migrated',
              needsConfirmation: !confirmed,
              ...(validFrom ? { validFrom } : {}),
              ...(confirmed ? { confirmedBy: testMe.id } : {}),
            },
          ],
        },
        { id: OLEG, userId: testSpouseId, kind: 'adult', displayName: 'Олег', relationships: [] },
        ...more,
      ],
    }),
  } as MessageInitShape<typeof MeSchema>)
}

describe('HouseholdPersons', () => {
  it('asks once to confirm the migrated marriage and sends the answer', async () => {
    let me = meWith(false)
    setTestMe(me)
    const sent: UpdateHouseholdRequest[] = []
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        getMe: () => ({ me }),
        updateHousehold: (req) => {
          sent.push(req)
          me = meWith(true, req.confirmRelationships[0]?.kind ?? 'married')
          return { me }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings?section=household', transport })
    const persons = await screen.findByTestId('settings-household-persons')
    expect(
      within(persons)
        .getAllByTestId('settings-household-person')
        .map((p) => p.textContent),
    ).toEqual(['Вера', 'Олег'])
    expect(within(persons).getByTestId('settings-household-relationship')).toHaveTextContent(
      'Вера и Олег: в браке',
    )
    const card = screen.getByTestId('settings-household-confirm')
    expect(card).toHaveTextContent('Подтвердите семейное положение')
    expect(card).toHaveTextContent('считает вас (Вера и Олег) супружеской парой')
    await user.click(within(card).getByRole('button', { name: 'Зарегистрированное партнёрство' }))
    await waitFor(() => expect(screen.queryByTestId('settings-household-confirm')).toBeNull())
    expect(sent).toHaveLength(1)
    expect(sent[0]?.confirmRelationships.map((c) => [c.id, c.kind])).toEqual([
      [REL, 'registered_partner'],
    ])
    expect(screen.getByTestId('settings-household-relationship')).toHaveTextContent(
      'Вера и Олег: зарегистрированное партнёрство',
    )
  })

  it('lists a child without a login and asks nothing once confirmed', async () => {
    setTestMe(
      meWith(
        true,
        'married',
        [{ id: 'c0000000-0000-4000-8000-000000000003', kind: 'child', displayName: 'Ника' }],
        '2019-06-01',
      ),
    )
    renderApp({ path: '/system/settings?section=household' })
    const persons = await screen.findByTestId('settings-household-persons')
    expect(
      within(persons)
        .getAllByTestId('settings-household-person')
        .map((p) => p.textContent),
    ).toEqual(['Вера', 'Олег', 'Ника · ребёнок'])
    // The start of a relationship reads as a date of the UI's language.
    expect(within(persons).getByTestId('settings-household-relationship')).toHaveTextContent(
      'Вера и Олег: в браке · с 01.06.2019',
    )
    expect(screen.queryByTestId('settings-household-confirm')).toBeNull()
  })
})
