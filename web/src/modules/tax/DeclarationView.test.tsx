import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { CitationKind, ItemStatus, TaxFindingStatus } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import {
  type FindingInit,
  finding,
  monitor,
  preloadViews,
  SPOUSE,
  taxTransport,
} from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

afterEach(() => {
  localStorage.clear()
  delete document.documentElement.dataset.privacy
})

describe('Декларация → позиции', () => {
  const book = {
    ...monitor,
    id: 'i2',
    description: 'Fachbuch',
    status: ItemStatus.CONFIRMED,
  }

  it('lists the items by status, filters them and decides one in its row', async () => {
    const { transport, calls } = taxTransport({ items: [monitor, book] })
    const { user, router } = renderApp({ path: '/papers/tax/2025/declaration/items', transport })
    const rows = await screen.findAllByTestId('tax-item-row')
    expect(rows).toHaveLength(2)
    expect(screen.getByTestId('tax-items-list')).toHaveTextContent('На проверке')
    expect(screen.getByTestId('tax-items-list')).toHaveTextContent('Подтверждённые')
    await user.click(screen.getByRole('radio', { name: /На проверке/ }))
    await waitFor(() => expect(screen.getAllByTestId('tax-item-row')).toHaveLength(1))
    expect(new URLSearchParams(router.state.location.search).get('status')).toBe('suggested')
    await user.click(within(screen.getByTestId('tax-item-row')).getByTestId('tax-item-reject'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxItem',
      req: { id: 'i1', status: 'ITEM_STATUS_REJECTED' },
    })
  })

  it('opens an item a link names in its drawer, with evidence and history', async () => {
    const { transport, calls } = taxTransport({ items: [monitor, book] })
    const { user } = renderApp({
      path: '/papers/tax/2025/declaration/items?open=tax_item:i2',
      transport,
    })
    const drawer = await screen.findByTestId('tax-item-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('Fachbuch'))
    expect(drawer).toHaveTextContent('R013')
    await user.click(within(drawer).getByRole('tab', { name: /История/ }))
    expect(await within(drawer).findByTestId('history-empty')).toBeInTheDocument()
    await user.click(within(drawer).getByTestId('tax-drawer-reopen'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({ id: 'i2', status: 'ITEM_STATUS_SUGGESTED' })
  })

  it('lets either spouse decide a household item; only its owner edits it', async () => {
    const theirs = {
      ...book,
      personUserId: SPOUSE,
      isMine: false,
      status: ItemStatus.SUGGESTED,
      purchaseLineId: 'pl1',
    }
    const { transport, calls } = taxTransport({ items: [theirs] })
    const { user } = renderApp({
      path: '/papers/tax/2025/declaration/items?open=tax_item:i2',
      transport,
    })
    const drawer = await screen.findByTestId('tax-item-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('изменить — только он'))
    expect(within(drawer).queryByTestId('tax-drawer-edit')).toBeNull()
    // The source purchase opens in its drawer (?open=kind:id).
    expect(within(drawer).getByTestId('tax-item-purchase')).toHaveAttribute(
      'href',
      '/papers/tax/2025/expenses/purchases?open=tax_purchase_line%3Apl1',
    )
    expect(within(screen.getByTestId('tax-item-row')).getByTestId('tax-item-confirm')).toBeVisible()
    await user.click(within(drawer).getByTestId('tax-drawer-confirm'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({ id: 'i2', status: 'ITEM_STATUS_CONFIRMED' })
  })

  it('opens the source insurance in its drawer', async () => {
    const { transport } = taxTransport({ items: [{ ...book, insuranceId: 'ins1' }] })
    renderApp({ path: '/papers/tax/2025/declaration/items?open=tax_item:i2', transport })
    const drawer = await screen.findByTestId('tax-item-drawer')
    expect(await within(drawer).findByTestId('tax-item-insurance')).toHaveAttribute(
      'href',
      '/papers/tax/2025/expenses/insurances?open=tax_insurance%3Ains1',
    )
  })

  it('adds a §35a item with its labour share in a form', async () => {
    const { transport, calls } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/items', transport })
    await screen.findByTestId('tax-item-row')
    await user.click(screen.getByTestId('tax-item-add'))
    const form = await screen.findByTestId('tax-item-form')
    await user.click(within(form).getByRole('button', { name: /Категория/ }))
    await user.click(await screen.findByRole('option', { name: 'Handwerkerleistung' }))
    await user.click(within(form).getByRole('button', { name: /Чья/ }))
    await user.click(await screen.findByRole('option', { name: 'домохозяйство' }))
    await user.type(within(form).getByRole('textbox', { name: 'Описание' }), 'Maler Müller')
    await user.type(within(form).getByRole('textbox', { name: /Сумма/ }), '620,50')
    await user.type(within(form).getByRole('textbox', { name: /Из них работы/ }), '400')
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'createTaxItem',
      req: {
        year: 2025,
        category: '35a.handwerker',
        description: 'Maler Müller',
        amount: '620.50',
        labourAmount: '400',
        visibility: 'VISIBILITY_HOUSEHOLD',
      },
    })
  })

  it('changes an item’s amount and work share', async () => {
    const { transport, calls } = taxTransport({ items: [book] })
    const { user } = renderApp({
      path: '/papers/tax/2025/declaration/items?open=tax_item:i2',
      transport,
    })
    await user.click(await screen.findByTestId('tax-drawer-edit'))
    const form = await screen.findByTestId('tax-item-edit')
    const share = within(form).getByRole('textbox', { name: /Доля работы/ })
    await user.clear(share)
    await user.type(share, '80')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      id: 'i2',
      description: 'Fachbuch',
      amount: '279',
      deductibleShare: '0.8',
      visibility: 'VISIBILITY_HOUSEHOLD',
    })
  })
})

describe('Декларация → лист', () => {
  it('shows the filing sheet per Anlage with Kennzahlen, sources and exports', async () => {
    const { transport } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/sheet', transport })
    const sheet = await screen.findByTestId('tax-sheet')
    await within(sheet).findByTestId('tax-sheet-tab-N')
    expect(
      within(sheet)
        .getAllByRole('tab')
        .map((t) => t.textContent),
    ).toEqual(['Mantelbogen', 'Anlage N', 'Anlage KAP'])
    const lines = screen.getAllByTestId('tax-sheet-line')
    expect(lines[0]).toHaveTextContent('110*')
    expect(lines[0]).toHaveTextContent(/60\s000,00\s€/)
    expect(
      within(lines[0] as HTMLElement).getByRole('link', { name: 'ACME GmbH' }),
    ).toHaveAttribute('href', '/papers/documents/00000000-0000-0000-0000-0000000000d1')
    expect(lines[1]).toHaveTextContent('Календарь')
    expect(screen.getByTestId('tax-sheet-csv')).toHaveAttribute(
      'href',
      'http://localhost:3000/api/tax/years/2025/sheet.csv',
    )
    expect(screen.getByTestId('tax-sheet-print')).toHaveAttribute('rel', 'noopener noreferrer')
    await user.click(screen.getByTestId('tax-sheet-tab-KAP'))
    expect(screen.getAllByTestId('tax-sheet-line')[0]).toHaveTextContent(/1\s480,00\s€/)
  })

  it('shows an employer’s payslips as one source linking to the year’s payslips', async () => {
    const { transport } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/sheet', transport })
    await within(await screen.findByTestId('tax-sheet')).findByTestId('tax-sheet-tab-N')
    const line = screen
      .getAllByTestId('tax-sheet-line')
      .find((l) => l.getAttribute('data-field') === 'lohnsteuer') as HTMLElement
    const chip = within(line).getByTestId('tax-sheet-payslips')
    expect(chip).toHaveTextContent('ACME GmbH · 2 расчётных листа')
    expect(chip).toHaveAttribute('href', '/plan/income?year=2025')
    expect(within(line).getAllByRole('link')).toHaveLength(1)
    await user.click(within(line).getByRole('button', { name: 'ACME GmbH · 2' }))
    expect(within(line).getAllByRole('link')).toHaveLength(3)
  })

  it('opens a document evidence in the viewer and keeps the way back to the sheet', async () => {
    const { transport } = taxTransport()
    const { user, router } = renderApp({ path: '/papers/tax/2025/declaration/sheet', transport })
    await within(await screen.findByTestId('tax-sheet')).findByTestId('tax-sheet-tab-N')
    const line = screen.getAllByTestId('tax-sheet-line')[0] as HTMLElement
    await user.click(within(line).getByRole('link', { name: 'ACME GmbH' }))
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        '/papers/documents/00000000-0000-0000-0000-0000000000d1',
      ),
    )
    expect(router.state.location.state).toEqual({
      returnTo: '/papers/tax/2025/declaration/sheet',
    })
  })
})

describe('Декларация → проверки', () => {
  it('shows a finding with its rule, records and laws, and hides it', async () => {
    const { transport, calls } = taxTransport()
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/checks', transport })
    const row = await screen.findByTestId('tax-finding')
    expect(row).toHaveTextContent('Verlustbescheinigung у TR')
    expect(row).toHaveTextContent('до 15.12.2026')
    expect(row).toHaveTextContent(/≈\s*301,00\s€/)
    expect(row).toHaveTextContent('R021')
    expect(row).toHaveTextContent('видно только вам')
    expect(within(row).getByRole('link', { name: 'TR' })).toHaveAttribute(
      'href',
      '/plan/invest/events?open=broker_event%3A00000000-0000-0000-0000-00000000be01',
    )
    expect(row).toHaveTextContent('Нормы и параметры: 1')
    await user.click(within(row).getByTestId('tax-finding-dismiss'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxFinding',
      req: { id: 'f1', status: 'UPDATE_TAX_FINDING_REQUEST_STATUS_DISMISSED' },
    })
  })

  it('restores a hidden finding from the list with the hidden ones', async () => {
    const hidden = { ...finding, status: TaxFindingStatus.DISMISSED }
    const { transport, calls } = taxTransport({ findings: [hidden] })
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/checks?all=1', transport })
    const row = await screen.findByTestId('tax-finding')
    expect(row).toHaveTextContent('скрыто')
    await user.click(within(row).getByTestId('tax-finding-reopen'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({ id: 'f1', status: 'UPDATE_TAX_FINDING_REQUEST_STATUS_OPEN' })
  })

  it('marks the finding a link names', async () => {
    const other = { ...finding, id: 'f2', title: 'Другая' }
    const { transport } = taxTransport({ findings: [other, finding] })
    renderApp({ path: '/papers/tax/2025/declaration/checks?open=tax_finding:f1', transport })
    const rows = await screen.findAllByTestId('tax-finding')
    expect(rows[1]).toHaveAttribute('aria-current', 'true')
    expect(rows[0]).not.toHaveAttribute('aria-current')
  })

  it('keeps a finding’s other records of a source beside its payslips link', async () => {
    const acme = (ref: string) => ({ kind: CitationKind.EVIDENCE, label: 'ACME GmbH', ref })
    const { transport } = taxTransport({
      findings: [
        {
          ...finding,
          citations: [
            acme('payslip:00000000-0000-0000-0000-0000000000a1'),
            acme('payslip:00000000-0000-0000-0000-0000000000a2'),
            acme('document:00000000-0000-0000-0000-0000000000d1'),
          ],
        } as FindingInit,
      ],
    })
    renderApp({ path: '/papers/tax/2025/declaration/checks', transport })
    const row = await screen.findByTestId('tax-finding')
    expect(
      within(row).getByRole('link', { name: 'ACME GmbH · 2 расчётных листа' }),
    ).toHaveAttribute('href', '/plan/income?year=2025')
    expect(within(row).getByRole('link', { name: 'ACME GmbH' })).toHaveAttribute(
      'href',
      '/papers/documents/00000000-0000-0000-0000-0000000000d1',
    )
  })

  it('counts a finding’s laws apart from its records and folds long record lists', async () => {
    const items = Array.from({ length: 7 }, (_, i) => ({
      kind: CitationKind.EVIDENCE,
      label: `Item ${i + 1}`,
      ref: `tax_item:00000000-0000-0000-0000-00000000000${i + 1}`,
    }))
    const { transport } = taxTransport({
      findings: [
        {
          ...finding,
          citations: [
            ...items,
            { kind: CitationKind.LAW, label: '§9 EStG', url: 'https://example.org/9' },
            { kind: CitationKind.LAW, label: '§10 EStG', url: 'https://example.org/10' },
          ],
        } as FindingInit,
      ],
    })
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/checks', transport })
    const row = await screen.findByTestId('tax-finding')
    expect(row).toHaveTextContent('Нормы и параметры: 2')
    expect(within(row).getAllByRole('link', { name: /^Item / })).toHaveLength(4)
    expect(within(row).getAllByRole('link', { name: /^Item / })[0]).toHaveAttribute(
      'href',
      '/papers/tax/2025/declaration/items?open=tax_item%3A00000000-0000-0000-0000-000000000001',
    )
    await user.click(within(row).getByTestId('tax-finding-evidence-more'))
    expect(within(row).getAllByRole('link', { name: /^Item / })).toHaveLength(7)
  })

  it('runs the rules from the checks', async () => {
    const { transport, calls } = taxTransport({ findings: [] })
    const { user } = renderApp({ path: '/papers/tax/2025/declaration/checks', transport })
    await screen.findByTestId('tax-findings-empty')
    await user.click(screen.getByTestId('tax-evaluate'))
    expect(await screen.findByTestId('tax-evaluated')).toHaveTextContent('Новых: 2')
    expect(calls).toEqual([{ method: 'evaluateTaxYear', req: { year: 2025 } }])
  })
})
