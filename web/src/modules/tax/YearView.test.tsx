import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { rpcError } from '../../test/transport.ts'
import { catalogue, preloadViews, SPOUSE, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

describe('Год и Bescheid → параметры', () => {
  it('lists the parameters with their sources, the deadlines and the persons', async () => {
    const { transport } = taxTransport()
    renderApp({ path: '/papers/tax/2025/year/params', transport })
    const params = await screen.findAllByTestId('tax-param')
    expect(params[0]).toHaveTextContent('Grundfreibetrag')
    expect(params[0]).toHaveTextContent('проверить')
    expect(params[1]).toHaveTextContent(/0,30\s€\/км/)
    expect(params[1]).toHaveTextContent('сверено')
    // Every unit reads in the UI language, every key has a name.
    expect(params[2]).toHaveTextContent('3 мес.')
    expect(params[3]).toHaveTextContent('Unterhalt §33a: Opfergrenze höchstens')
    expect(params[3]).toHaveTextContent('50 %')
    expect(params[3]).not.toHaveTextContent('unterhalt_opfer_max')
    // The parameter names are the catalogue's terms, German in the Russian UI.
    expect(params[0]?.firstElementChild?.firstElementChild).toHaveAttribute('lang', 'de')
    expect(screen.getByTestId('tax-deadlines')).toHaveTextContent('01.03.2027')
    // The year's choices and the persons' read the catalogue: the choice's label and the option's.
    expect(screen.getByTestId('tax-year-choice-assessment')).toHaveTextContent(
      'автоматически (что дешевле)',
    )
    const persons = screen.getAllByTestId('tax-person')
    expect(persons).toHaveLength(2)
    expect(persons[0]).toHaveTextContent('Steuerklasse: IV')
    expect(persons[0]).toHaveTextContent('11 км до работы')
    // A choice at its default (no church tax, the automatic commute claim) is not repeated.
    expect(persons[0]).not.toHaveTextContent('Kirchensteuer')
  })

  it('builds the person form from the catalogue: its choices, options and hints', async () => {
    const cat = catalogue(2025)
    const church = cat.choices?.find((c) => c.key === 'church')
    if (church) church.options = [...(church.options ?? []), { key: 'jd', label: 'jüdisch' }]
    const { transport } = taxTransport({ tax: { getTaxCatalogue: () => ({ catalogue: cat }) } })
    const { user } = renderApp({ path: '/papers/tax/2025/year/params', transport })
    const persons = await screen.findAllByTestId('tax-person')
    await user.click(within(persons[0] as HTMLElement).getByTestId('tax-person-edit'))
    const form = await screen.findByTestId('tax-person-form')
    // The commute claim's option says what it means.
    expect(form).toHaveTextContent('Фактические расходы на проездные')
    await user.click(within(form).getByRole('button', { name: /Kirchensteuer/ }))
    expect(await screen.findByRole('option', { name: 'jüdisch' })).toBeInTheDocument()
  })

  it('changes a person in a form: Steuerklasse and the commute claim', async () => {
    const { transport, calls } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/year/params', transport })
    const persons = await screen.findAllByTestId('tax-person')
    await user.click(within(persons[1] as HTMLElement).getByTestId('tax-person-edit'))
    const form = await screen.findByTestId('tax-person-form')
    expect(form).toHaveTextContent('Boris · 2025')
    await user.click(within(form).getByRole('button', { name: /Steuerklasse/ }))
    await user.click(await screen.findByRole('option', { name: 'V' }))
    // The commute claim: the Entfernungspauschale only, never the transit passes (R010).
    await user.click(within(form).getByRole('button', { name: /Дорога на работу/ }))
    await user.click(await screen.findByRole('option', { name: 'Только Entfernungspauschale' }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxPerson',
      req: {
        year: 2025,
        userId: SPOUSE,
        choices: { tax_class: 'V', church: 'none', state: '', commute_mode: 'pauschale' },
        employed: true,
      },
    })
  })

  // The server names a refused choice choices.<key> by field names, which reach the web camel-cased
  // ("choices.taxClass"); the form's select of that choice shows the refusal.
  it('shows a choice the server refuses on its select', async () => {
    const { transport } = taxTransport({
      tax: {
        updateTaxPerson: () => {
          throw rpcError(AppError.INVALID_ARGUMENT, 'invalid_argument', {
            violations: { 'choices.tax_class': 'choices.value' },
          })
        },
      },
    })
    const { user } = renderApp({ path: '/papers/tax/2025/year/params', transport })
    const persons = await screen.findAllByTestId('tax-person')
    await user.click(within(persons[0] as HTMLElement).getByTestId('tax-person-edit'))
    const form = await screen.findByTestId('tax-person-form')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Проверьте значение')).toBeInTheDocument()
    expect(form).toBeInTheDocument()
  })

  it('changes the assessment, the status and the advisor of the year', async () => {
    const { transport, calls } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/year/params', transport })
    await user.click(await screen.findByTestId('tax-year-edit'))
    const form = await screen.findByTestId('tax-year-form')
    await user.click(within(form).getByRole('button', { name: /Вид оценки/ }))
    await user.click(await screen.findByRole('option', { name: /раздельная/ }))
    await user.click(within(form).getByRole('button', { name: /Статус/ }))
    await user.click(await screen.findByRole('option', { name: 'подана' }))
    await user.click(within(form).getByRole('checkbox', { name: /Steuerberater/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxYear',
      req: {
        year: 2025,
        choices: { assessment: 'separate' },
        status: 'YEAR_STATUS_FILED',
        withAdvisor: true,
      },
    })
  })
})
