import { create } from '@bufbuild/protobuf'
import { act, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { setMe } from '../../app/me.ts'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Locale, MeSchema } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { Assessment, AssessmentChoice, YearStatus } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { meInEnglish, setTestMe, testMe } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { rpcError } from '../../test/transport.ts'
import {
  catalogue,
  eur,
  finding,
  ME,
  overview,
  preloadViews,
  SPOUSE,
  taxTransport,
  variant,
  years,
} from './fixtures.test-utils.ts'
import { messages } from './i18n.ts'
import { defaultYear, legacyTarget, OLD_VIEWS, taxPath } from './paths.ts'

setupMswServer()
preloadViews()

const at = (router: { state: { location: { pathname: string; search: string } } }) =>
  router.state.location.pathname + router.state.location.search

describe('defaultYear', () => {
  it('opens the last finished year', () => {
    const ys = years.map((y) => ({ year: y.year ?? 0 }))
    expect(defaultYear(ys, new Date('2026-11-20'))).toBe(2025)
    expect(defaultYear(ys, new Date('2025-03-01'))).toBe(2026)
    expect(defaultYear([], new Date())).toBeUndefined()
  })
})

// Every old address of the page (the 14 ?view= views, the record parameters, ?open=, /nebenkosten)
// lands on its view of the new routes (PLAN §2.2).
describe('old addresses', () => {
  const expected: Record<string, string> = {
    summary: '/papers/tax/2025/summary',
    purchases: '/papers/tax/2025/expenses/purchases',
    arbeitszimmer: '/papers/tax/2025/expenses/workroom',
    trips: '/papers/tax/2025/expenses/trips',
    insurances: '/papers/tax/2025/expenses/insurances',
    medical: '/papers/tax/2025/expenses/medical',
    unterhalt: '/papers/tax/2025/expenses/unterhalt',
    nebenkosten: '/papers/tax/2025/expenses/nebenkosten',
    items: '/papers/tax/2025/declaration/items',
    sheet: '/papers/tax/2025/declaration/sheet',
    checks: '/papers/tax/2025/declaration/checks',
    params: '/papers/tax/2025/year/params',
    bescheid: '/papers/tax/2025/year/bescheid',
    simulator: '/papers/tax/2025/year/simulator',
  }

  it('maps each of the 14 views', () => {
    expect(Object.keys(OLD_VIEWS).sort()).toEqual(Object.keys(expected).sort())
    for (const [view, path] of Object.entries(expected)) {
      expect(legacyTarget(`?year=2025&view=${view}`, [2025, 2026], 2026), view).toBe(path)
    }
    // No year, or one without parameters: the default year.
    expect(legacyTarget('?view=sheet', [2025, 2026], 2025)).toBe(
      '/papers/tax/2025/declaration/sheet',
    )
    expect(legacyTarget('?year=2019&view=sheet', [2025], 2025)).toBe(
      '/papers/tax/2025/declaration/sheet',
    )
    expect(legacyTarget('?view=nonsense', [2025], 2025)).toBe('/papers/tax/2025/summary')
    // Names of Object.prototype are no views or kinds.
    expect(legacyTarget('?view=constructor', [2025], 2025)).toBe('/papers/tax/2025/summary')
    expect(legacyTarget('?view=__proto__', [2025], 2025)).toBe('/papers/tax/2025/summary')
    expect(legacyTarget('?open=__proto__:x', [2025], 2025)).toBe(
      '/papers/tax/2025/summary?open=__proto__%3Ax',
    )
    expect(legacyTarget('?open=toString:x', [2025], 2025)).toBe(
      '/papers/tax/2025/summary?open=toString%3Ax',
    )
  })

  it('turns the record parameters into ?open= on their section', () => {
    expect(legacyTarget('?year=2025&view=items&item=i1', [2025], 2025)).toBe(
      '/papers/tax/2025/declaration/items?open=tax_item%3Ai1',
    )
    expect(legacyTarget('?year=2025&finding=f1', [2025], 2025)).toBe(
      '/papers/tax/2025/declaration/checks?open=tax_finding%3Af1',
    )
    expect(legacyTarget('?open=tax_item%3Ai1&scope=household', [2025], 2025)).toBe(
      '/papers/tax/2025/declaration/items?open=tax_item%3Ai1&scope=household',
    )
    expect(legacyTarget('?open=tax_finding:f1', [2025], 2025)).toBe(
      '/papers/tax/2025/declaration/checks?open=tax_finding%3Af1',
    )
    expect(legacyTarget('?year=2025&line=l1', [2025], 2025)).toBe(
      '/papers/tax/2025/expenses/purchases?open=tax_purchase_line%3Al1',
    )
    expect(legacyTarget('?year=2025&view=insurances&ins=p1', [2025], 2025)).toBe(
      '/papers/tax/2025/expenses/insurances?open=tax_insurance%3Ap1',
    )
    // The records of Расходы open on their sections.
    for (const [kind, section] of [
      ['tax_trip', 'trips'],
      ['tax_purchase_line', 'purchases'],
      ['tax_insurance', 'insurances'],
      ['tax_unterhalt_recipient', 'unterhalt'],
      ['tax_nebenkosten', 'nebenkosten'],
    ]) {
      expect(legacyTarget(`?year=2025&open=${kind}:x1`, [2025], 2025)).toBe(
        `/papers/tax/2025/expenses/${section}?open=${kind}%3Ax1`,
      )
    }
  })

  const redirects: [string, string][] = [
    ['/tax', '/papers/tax/2025/summary'],
    ['/papers/tax', '/papers/tax/2025/summary'],
    ['/papers/tax/2026', '/papers/tax/2026/summary'],
    ['/tax?year=2026&view=sheet', '/papers/tax/2026/declaration/sheet'],
    ['/tax?year=2025&view=purchases', '/papers/tax/2025/expenses/purchases'],
    ['/tax?year=2025&view=items&item=i1', '/papers/tax/2025/declaration/items?open=tax_item%3Ai1'],
    ['/tax?year=2025&finding=f1', '/papers/tax/2025/declaration/checks?open=tax_finding%3Af1'],
    ['/papers/tax?open=tax_item%3Ai1', '/papers/tax/2025/declaration/items?open=tax_item%3Ai1'],
    // links.record(kind, id, { params: { year } }) of a caller that knows the year.
    [
      '/papers/tax?year=2026&open=tax_item%3Ai1',
      '/papers/tax/2026/declaration/items?open=tax_item%3Ai1',
    ],
    ['/nebenkosten', '/papers/tax/2025/expenses/nebenkosten'],
    // A wrong part of a new address: the nearest one that exists.
    ['/papers/tax/2025/declaration', '/papers/tax/2025/declaration/items'],
    ['/papers/tax/2025/year', '/papers/tax/2025/year/params'],
    ['/papers/tax/2025/year/nonsense', '/papers/tax/2025/year/params'],
    ['/papers/tax/2025/nonsense', '/papers/tax/2025/summary'],
    ['/papers/tax/2025/summary/items', '/papers/tax/2025/summary'],
    ['/papers/tax/2031/declaration/sheet', '/papers/tax/2026/declaration/sheet'],
  ]
  for (const [from, to] of redirects) {
    it(`redirects ${from}`, async () => {
      const { transport } = taxTransport()
      const { router } = renderApp({ path: from, transport })
      await waitFor(() => expect(at(router)).toBe(to))
    })
  }

  it('builds the record links of the server for a year (resolver and tool URLs)', () => {
    expect(taxPath(2025, 'declaration', 'items', { open: 'tax_item:i1' })).toBe(
      '/papers/tax/2025/declaration/items?open=tax_item%3Ai1',
    )
  })
})

describe('TaxPage', () => {
  it('shows the summary: banner, estimate, items to review, what is missing and the Anlagen', async () => {
    const { transport } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/summary', transport })
    const banner = await screen.findByTestId('tax-disclaimer')
    expect(banner).toHaveTextContent('§6 Nr. 2 StBerG')
    expect(banner).toHaveTextContent('Срок без консультанта прошёл 31.07.2026')
    expect(banner).toHaveTextContent('Antragsveranlagung до 31.12.2029')
    expect(screen.queryByTestId('tax-disclaimer-more')).toBeNull()
    await user.click(screen.getByTestId('tax-disclaimer-toggle'))
    expect(screen.getByTestId('tax-disclaimer-more')).toHaveTextContent(
      'В ELSTER ничего не отправляется',
    )

    const estimate = await screen.findByTestId('tax-kpi-estimate')
    expect(estimate).toHaveTextContent('Совместная оценка (Splitting)')
    expect(estimate).toHaveTextContent(/\+1\s262,00\s€/)
    expect(estimate).toHaveTextContent(/раздельная: \+318,00\s€/)
    expect(screen.getByTestId('tax-kpi-35a')).toHaveTextContent(
      '12 ждут проверки · 3 без доказательств',
    )
    expect(screen.getByTestId('tax-kpi-findings')).toHaveTextContent(/≈ 540,00\s€/)

    const missing = await screen.findByTestId('tax-finding')
    expect(missing).toHaveTextContent('Verlustbescheinigung у TR')
    expect(missing).toHaveTextContent('до 15.12.2026')
    expect(missing).toHaveTextContent(/≈ 301,00\s€/)
    expect(within(missing).getByRole('link')).toHaveAttribute(
      'href',
      '/papers/tax/2025/declaration/checks?open=tax_finding%3Af1',
    )

    const review = await screen.findByTestId('tax-review-row')
    expect(review).toHaveTextContent('Arbeitsmittel: Amazon: Monitor 27"')
    expect(review).toHaveTextContent('мой')
    expect(within(review).getByRole('link', { name: 'платёж' })).toHaveAttribute(
      'href',
      '/money?open=transaction%3A00000000-0000-0000-0000-0000000000c1',
    )

    const calc = screen.getByTestId('tax-estimate')
    expect(within(calc).getByTestId('tax-calc-total')).toHaveTextContent(
      /Erstattung\s*\+1\s262,00\s€/,
    )
    expect(calc).toHaveTextContent(/zu versteuerndes Einkommen\s*79\s928,00\s€/)

    const forms = screen.getAllByTestId('tax-form')
    expect(forms.map((f) => f.textContent)).toEqual([
      'Mantelbogenготово',
      'Anlage N · мой2',
      'Anlage KAP · мой50 %',
    ])
    expect(screen.getByTestId('tax-source-workdays')).toHaveTextContent('не подключено')
    expect(screen.getByTestId('tax-source-capital')).toHaveTextContent('ошибка')
    // Tax is household-wide: no scope switcher.
    expect(screen.queryByTestId('scope-switcher')).not.toBeInTheDocument()
  })

  it('shows how far each person is from the Pauschbetrag', async () => {
    const income = (userId: string, over: Record<string, unknown>) => ({
      userId,
      gross: eur('60000.00'),
      entfernung: eur('380.00'),
      homeoffice: eur('300.00'),
      homeofficeDays: 50,
      werbungskosten: eur('1230.00'),
      lumpSum: true,
      einkuenfteN: eur('58770.00'),
      vorsorge: eur('9000.00'),
      wkActual: eur('680.00'),
      lumpSumAmount: eur('1230.00'),
      lumpSumLeft: eur('550.00'),
      employerCommute: eur('0.00'),
      unionOnTop: eur('0.00'),
      ...over,
    })
    const { transport } = taxTransport({
      overview: overview({
        incomes: [
          income(ME, { employerCommute: eur('180.00'), unionOnTop: eur('240.00') }),
          income(SPOUSE, {
            wkActual: eur('1500.00'),
            lumpSumLeft: eur('0.00'),
            lumpSum: false,
            werbungskosten: eur('1500.00'),
          }),
        ],
      }),
    })
    renderApp({ path: '/papers/tax/2026/summary', transport })
    const rows = await screen.findAllByTestId('tax-wk-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent(
      /До Pauschbetrag осталось 550,00\s€: сейчас 680,00\s€ из 1\s230,00\s€/,
    )
    expect(rows[0]).toHaveTextContent(/проезд от работодателя −180,00\s€/)
    expect(rows[0]).toHaveTextContent(/профсоюз \+240,00\s€ сверх Pauschbetrag/)
    expect(rows[1]).toHaveTextContent(/Выше Pauschbetrag на 270,00\s€/)
    expect(within(rows[1] as HTMLElement).getByTestId('tax-wk-other')).toHaveTextContent(
      'приватны и здесь не учтены',
    )
    expect(within(rows[0] as HTMLElement).queryByTestId('tax-wk-other')).toBeNull()
    expect(within(rows[0] as HTMLElement).getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '55',
    )
    expect(screen.getByTestId('tax-kpi-wk')).toHaveTextContent(/до Pauschale ещё 550,00\s€/)
  })

  it('runs the rules and confirms an item from the summary', async () => {
    const { transport, calls } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/summary', transport })
    await user.click(await screen.findByTestId('tax-evaluate'))
    expect(await screen.findByTestId('tax-evaluated')).toHaveTextContent(
      'Новых: 2 · обновлено: 4 · закрыто: 1',
    )
    await user.click(await screen.findByTestId('tax-item-confirm'))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls).toEqual([
      { method: 'evaluateTaxYear', req: { year: 2025 } },
      { method: 'updateTaxItem', req: { id: 'i1', status: 'ITEM_STATUS_CONFIRMED' } },
    ])
  })

  it('works with nothing connected yet', async () => {
    // No joint variant: one person.
    const plain = taxTransport({
      overview: () => {
        const o = overview({
          chosen: Assessment.SEPARATE,
          recommended: Assessment.SEPARATE,
          separate: variant(Assessment.SEPARATE, '-120.00'),
          forms: [],
          items: {},
          findings: { effectTotal: eur('0.00') },
          sources: [{ name: 1, sourceKey: 'wages', state: 3 }],
        })
        delete o.joint
        return o
      },
      findings: [],
      items: [],
    })
    renderApp({ path: '/papers/tax/2025/summary', transport: plain.transport })
    const estimate = await screen.findByTestId('tax-kpi-estimate')
    expect(estimate).toHaveTextContent('Оценка')
    expect(estimate).toHaveTextContent(/−120,00\s€/)
    expect(estimate).toHaveTextContent('ожидаемая доплата')
    expect(await screen.findByTestId('tax-findings-empty')).toBeInTheDocument()
    expect(await screen.findByText('Всё проверено.')).toBeInTheDocument()
    expect(screen.getByText('Данных для Anlagen пока нет.')).toBeInTheDocument()
    expect(screen.getByTestId('tax-source-wages')).toHaveTextContent('не подключено')
  })

  it('explains a failed load and retries', async () => {
    const failing = { current: true }
    const { transport } = taxTransport({ overviewError: failing })
    const { user } = renderApp({ path: '/papers/tax/2025/summary', transport })
    expect(await screen.findByTestId('tax-error')).toHaveTextContent(
      'для этого года нет параметров',
    )
    failing.current = false
    await user.click(screen.getByRole('button', { name: 'Повторить' }))
    expect(await screen.findByTestId('tax-kpi-estimate')).toBeInTheDocument()
  })

  // Without the catalogue the pickers would be empty and the labels keys: the page says so.
  it('explains a catalogue that fails to load and retries', async () => {
    const failing = { current: true }
    const { transport } = taxTransport({
      tax: {
        getTaxCatalogue: (req) => {
          if (failing.current) throw rpcError(AppError.TAX_YEAR_UNSUPPORTED, 'tax_year_unsupported')
          return { catalogue: catalogue(req.year) }
        },
      },
    })
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/items', transport })
    expect(await screen.findByTestId('tax-error')).toHaveTextContent(
      'для этого года нет параметров',
    )
    failing.current = false
    await user.click(screen.getByRole('button', { name: 'Повторить' }))
    expect(await screen.findByTestId('tax-section-sheet')).toHaveTextContent('Лист')
  })

  // The catalogue's labels are in the stored language: a stored switch fetches them again.
  it('fetches the labels again once a language switch is stored', async () => {
    let asked = 0
    const { transport } = taxTransport({
      tax: {
        getTaxCatalogue: (req) => {
          asked++
          return { catalogue: catalogue(req.year) }
        },
      },
    })
    setTestMe({ localeTag: 'ru' })
    const { queryClient } = renderApp({ path: '/papers/tax/2025/year/params', transport })
    await screen.findByTestId('tax-deadlines')
    expect(asked).toBe(1)
    act(() =>
      setMe(
        queryClient,
        transport,
        create(MeSchema, { ...testMe, locale: Locale.EN, localeTag: 'en' }),
      ),
    )
    await waitFor(() => expect(asked).toBe(2))
  })

  it('refreshes what is missing when the rules report new findings over SSE', async () => {
    let list: (typeof finding)[] = []
    const { transport } = taxTransport({ findings: () => list })
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/papers/tax/2025/summary', transport, createEventSource: factory })
    await screen.findByTestId('tax-findings-empty')
    list = [finding]
    act(() => {
      instances[0]?.open()
      instances[0]?.emit(
        'notice',
        { kind: 'tax.finding_created', subject_kind: 'tax_finding', subject_id: 'f1' },
        'e1',
      )
    })
    expect(await screen.findByTestId('tax-finding')).toHaveTextContent('Verlustbescheinigung')
  })

  it('switches the year with the picker and the views with the tabs', async () => {
    const { transport } = taxTransport()
    const { user, router } = renderApp({ path: '/papers/tax/2025/summary', transport })
    await screen.findByTestId('tax-kpi-estimate')
    await user.click(screen.getByTestId('period-next'))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2026/summary'))
    await user.click(screen.getByTestId('tax-tab-declaration'))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2026/declaration/items'))
    await user.click(await screen.findByTestId('tax-section-sheet'))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2026/declaration/sheet'))
    await user.click(await screen.findByTestId('tax-tab-year'))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2026/year/params'))
    // A year the list does not have is not offered: the picker stops at the last one.
    expect(screen.getByTestId('period-next')).toBeDisabled()
  })

  it('offers only the years that have parameters', async () => {
    const { transport } = taxTransport({
      years: [
        { year: 2026, status: YearStatus.OPEN, assessment: AssessmentChoice.AUTO },
        { year: 2023, status: YearStatus.OPEN, assessment: AssessmentChoice.AUTO },
      ],
    })
    const { user, router } = renderApp({ path: '/papers/tax/2026/summary', transport })
    await screen.findByTestId('tax-kpi-estimate')
    // ‹ steps over 2025 and 2024, which have none.
    await user.click(screen.getByTestId('period-prev'))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2023/summary'))
    expect(screen.getByTestId('period-prev')).toBeDisabled()
    await user.click(screen.getByTestId('tax-year'))
    expect(await screen.findByTestId('period-year-2024')).toBeDisabled()
    expect(screen.getByTestId('period-year-2026')).toBeEnabled()
  })

  it('shows Расходы as a menu of its sections with their counts', async () => {
    const { transport } = taxTransport({
      trips: {
        listTaxTrips: (req) => ({
          overview: { year: req.year, trips: [{ id: 't1' }, { id: 't2' }] },
        }),
      },
    })
    const { user, router } = renderApp({ path: '/papers/tax/2025/expenses', transport })
    const nav = await screen.findByTestId('tax-expenses-nav')
    expect(
      within(nav)
        .getAllByRole('link')
        .map((l) => l.textContent?.replace(/[\d—]+$/, '')),
    ).toEqual([
      'Покупки',
      'Кабинет',
      'Поездки',
      'Страховки',
      'Медицина',
      'Unterhalt',
      'Nebenkosten',
    ])
    await waitFor(() =>
      expect(within(nav).getByTestId('tax-expenses-count-trips')).toHaveTextContent('2'),
    )
    expect(within(nav).getByTestId('tax-expenses-count-medical')).toHaveTextContent('—')
    expect(screen.getByTestId('tax-expenses-hint')).toBeInTheDocument()
    await user.click(within(nav).getByRole('link', { name: /Кабинет/ }))
    await waitFor(() => expect(at(router)).toBe('/papers/tax/2025/expenses/workroom'))
    await waitFor(() =>
      expect(within(nav).getByRole('link', { name: /Кабинет/ })).toHaveAttribute(
        'aria-current',
        'page',
      ),
    )
  })

  it('speaks English', async () => {
    meInEnglish()
    const { transport } = taxTransport()
    renderApp({ path: '/papers/tax/2025/summary', locale: 'en', transport })
    expect(await screen.findByTestId('tax-kpi-estimate')).toHaveTextContent(
      'Joint assessment (Splitting)',
    )
    expect(screen.getByTestId('tax-disclaimer')).toHaveTextContent('not tax advice')
  })

  it('has the same keys in both languages', () => {
    expect(Object.keys(messages.en).sort()).toEqual(Object.keys(messages.ru).sort())
  })
})

describe('tax i18n', () => {
  it('spells the English sheet labels "Filing", not "Filling"', () => {
    expect(messages.en['view.sheet']).toBe('Filing sheet')
    for (const text of Object.values(messages.en)) expect(text).not.toMatch(/Filling/)
  })
})
