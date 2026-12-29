import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  AddressSchema,
  type Me,
  MeSchema,
  Role,
  type UpdateHouseholdRequest,
} from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { IdentityService, setTestMe, testMe } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'

setupMswServer()

const settled = {
  country: 'DE',
  region: 'DE-BE',
  timezone: 'Europe/Berlin',
  currency: 'EUR',
  localeDefault: 'en',
  address: { street: '', postalCode: '12345', locality: 'Musterstadt' },
}

// testMe with other settings of its household. Spreading a message keeps its type, so create()
// takes it as it is: the nested address must be a message already.
function meWith(patch: Partial<MessageInitShape<typeof MeSchema>>, household = settled): Me {
  return create(MeSchema, {
    ...testMe,
    ...patch,
    household: {
      ...testMe.household,
      ...household,
      address: create(AddressSchema, household.address),
    },
  } as MessageInitShape<typeof MeSchema>)
}

describe('HouseholdSettings', () => {
  it('shows a member where the household lives, without a way to change it', async () => {
    setTestMe(meWith({ role: Role.MEMBER }))
    renderApp({ path: '/system/settings?section=household' })
    const where = await screen.findByTestId('settings-household-where')
    expect(where).toHaveTextContent('Где живёт домохозяйство')
    expect(where).toHaveTextContent('Изменить их может только владелец.')
    await waitFor(() =>
      expect(screen.getByTestId('settings-household-country')).toHaveTextContent('Германия (DE)'),
    )
    expect(screen.getByTestId('settings-household-region')).toHaveTextContent('DE-BE')
    expect(screen.getByTestId('settings-household-timezone')).toHaveTextContent('Europe/Berlin')
    expect(screen.getByTestId('settings-household-currency')).toHaveTextContent('EUR')
    expect(screen.getByTestId('settings-household-locale')).toHaveTextContent('English')
    expect(screen.getByTestId('settings-household-address')).toHaveTextContent('12345 Musterstadt')
    expect(screen.queryByTestId('settings-household-edit')).toBeNull()
  })

  it('lets the owner move the household and saves every setting at once', async () => {
    let me = meWith({})
    setTestMe(me)
    const sent: UpdateHouseholdRequest[] = []
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        getMe: () => ({ me }),
        updateHousehold: (req) => {
          sent.push(req)
          me = meWith(
            {},
            {
              country: req.country ?? '',
              region: req.region ?? '',
              timezone: req.timezone ?? '',
              currency: req.currency ?? '',
              localeDefault: req.localeDefault ?? '',
              address: {
                street: req.address?.street ?? '',
                postalCode: req.address?.postalCode ?? '',
                locality: req.address?.locality ?? '',
              },
            },
          )
          return { me }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings?section=household', transport })
    const edit = await screen.findByTestId('settings-household-edit')
    await waitFor(() => expect(edit).toBeEnabled())
    await user.click(edit)
    const form = await screen.findByTestId('settings-household-form')

    // Another country: the Berlin region does not go along, the country's own code replaces it.
    await user.click(within(form).getByRole('button', { name: /Страна/ }))
    await user.click(await screen.findByRole('option', { name: 'Нидерланды' }))
    const region = within(form).getByRole('textbox', { name: /Регион/ })
    await waitFor(() => expect(region).toHaveValue('NL'))
    const postal = within(form).getByRole('textbox', { name: /Индекс/ })
    await user.clear(postal)
    await user.type(postal, '1234 AB')
    const city = within(form).getByRole('textbox', { name: /Город/ })
    await user.clear(city)
    await user.type(city, 'Teststad')
    await user.click(within(form).getByTestId('settings-household-save'))

    await waitFor(() => expect(sent).toHaveLength(1))
    expect(sent[0]).toMatchObject({
      country: 'NL',
      region: 'NL',
      timezone: 'Europe/Berlin',
      currency: 'EUR',
      localeDefault: 'en',
      address: { street: '', postalCode: '1234 AB', locality: 'Teststad' },
    })
    await waitFor(() =>
      expect(screen.getByTestId('settings-household-country')).toHaveTextContent('Нидерланды (NL)'),
    )
    expect(screen.getByTestId('settings-household-address')).toHaveTextContent('1234 AB Teststad')
    expect(
      within(screen.getByTestId('settings-household-where')).getByRole('status'),
    ).toHaveTextContent('Сохранено.')
  })

  it('keeps a region of another country and a malformed postal code from being saved', async () => {
    setTestMe(meWith({}))
    const { user } = renderApp({ path: '/system/settings?section=household' })
    const edit = await screen.findByTestId('settings-household-edit')
    await waitFor(() => expect(edit).toBeEnabled())
    await user.click(edit)
    const form = await screen.findByTestId('settings-household-form')
    const save = within(form).getByTestId('settings-household-save')
    await waitFor(() => expect(save).toBeEnabled())

    const region = within(form).getByRole('textbox', { name: /Регион/ })
    await user.clear(region)
    await user.type(region, 'nl')
    expect(region).toHaveValue('NL')
    expect(form).toHaveTextContent('Регион страны DE: DE или DE-…')
    expect(save).toBeDisabled()
    await user.clear(region)
    await user.type(region, 'de-by')
    await waitFor(() => expect(save).toBeEnabled())

    const postal = within(form).getByRole('textbox', { name: /Индекс/ })
    await user.clear(postal)
    await user.type(postal, '12;45')
    expect(form).toHaveTextContent('Только буквы, цифры, пробелы и дефисы')
    expect(save).toBeDisabled()

    // Cancel leaves everything as it was.
    await user.click(within(form).getByTestId('settings-household-cancel'))
    expect(screen.queryByTestId('settings-household-form')).toBeNull()
    expect(screen.getByTestId('settings-household-region')).toHaveTextContent('DE-BE')
  })

  it('shows what the server refused', async () => {
    setTestMe(meWith({}))
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        updateHousehold: () => {
          throw rpcError(AppError.FORBIDDEN, 'forbidden')
        },
      }),
    )
    const { user } = renderApp({ path: '/system/settings?section=household', transport })
    const edit = await screen.findByTestId('settings-household-edit')
    await waitFor(() => expect(edit).toBeEnabled())
    await user.click(edit)
    const form = await screen.findByTestId('settings-household-form')
    await user.click(within(form).getByTestId('settings-household-save'))
    expect(await within(form).findByRole('alert')).toHaveTextContent('нет доступа')
    // The form stays open with what the person entered.
    expect(within(form).getByRole('textbox', { name: /Регион/ })).toHaveValue('DE-BE')
  })
})
