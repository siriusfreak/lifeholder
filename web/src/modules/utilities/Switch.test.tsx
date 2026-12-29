import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/utilities.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import utilitiesModule from './index.ts'

type S = components['schemas']
type Contract = S['Contract']
type ContractView = S['ContractView']
type Overview = S['Overview']
type Step = S['Step']

setupMswServer()

// Invented suppliers and numbers only (§9.71 tests).
function contract(id: string, provider: string, extra: Partial<Contract>): ContractView {
  return {
    contract: {
      id,
      kind: 'electricity',
      provider,
      payee: '',
      customer_number: '',
      meter_number: 'ZN-0000123456',
      unit: 'kwh',
      reminders: true,
      notes: '',
      mine: true,
      shared: true,
      meter_id: 'm1',
      supply_type: 'normal',
      status: 'active',
      contract_number: '',
      notice: { month_end: false, anytime: false },
      bonus: {},
      final_bill: {},
      origin: 'letter',
      ...extra,
    },
    readings: [],
    payments: [],
    bills: [],
    prices: [],
    findings: [],
  }
}

function step(name: string, state: Step['state'], title: string, extra: Partial<Step> = {}): Step {
  return { name, state, title, notes: '', escalated: false, evidence: [], ...extra }
}

const old = contract('c-old', 'Stromdiscount Beispiel GmbH', {
  supply_from: '2026-01-01',
  supply_to: '2027-03-31',
  status: 'ended',
})
old.estimate = {
  from: '2026-01-01',
  to: '2027-03-31',
  units: '900',
  paid: '400.00',
  cost: '280.00',
  balance: '120.00',
  low: '100.00',
  high: '140.00',
  interpolated: true,
  open: false,
}
const basic = contract('c-basic', 'Stadtwerke Musterstadt', {
  supply_type: 'basic_supply',
  supply_from: '2027-04-01',
})

const overview: Overview = {
  today: '2027-04-20',
  contracts: [old, basic],
  meters: [
    {
      meter: {
        id: 'm1',
        kind: 'electricity',
        meter_number: 'ZN-0000123456',
        malo_present: true,
        unit: 'kwh',
        label: '',
        mine: true,
        shared: true,
      },
      readings: [],
      years: [],
      contract_ids: ['c-old', 'c-basic'],
    },
  ],
  switches: [
    {
      switch: {
        id: 's1',
        meter_id: 'm1',
        from_contract_id: 'c-old',
        via_contract_id: 'c-basic',
        channel: 'unknown',
        origin: 'letter',
        suggested: true,
        mine: true,
        shared: true,
      },
      state: 'in_basic_supply',
      steps: [
        step('reading_basic', 'overdue', 'Reading at the start of the basic supply (01.04.2027)', {
          due: '2027-04-12',
        }),
        step('final_bill_from', 'due', 'Final bill of Stromdiscount Beispiel GmbH by 12.05.2027', {
          due: '2027-05-12',
          evidence: [{ kind: 'document', id: 'd1' }],
        }),
        step('refund_from', 'waiting', 'Refund from Stromdiscount Beispiel GmbH', {
          receivable_key: 'utilities.refund:c-old',
        }),
      ],
      next_step: step(
        'reading_basic',
        'overdue',
        'Reading at the start of the basic supply (01.04.2027)',
      ),
    },
  ],
  letters: [
    {
      letter: {
        id: 'l1',
        source: 'document',
        document_id: 'd2',
        kind: 'basic_supply',
        supplier: 'Stadtwerke Musterstadt',
        quote: 'Seit dem 01.04.2027 beliefern wir Sie in der Grundversorgung.',
        title: 'Willkommen',
        status: 'new',
        meter_id: 'm1',
        applied_fields: [],
        conflict: false,
        mine: true,
        shared: true,
      },
      diffs: [
        { field: 'supply_from', current: '', proposed: '2027-04-01' },
        { field: 'abschlag', current: '', proposed: '100' },
      ],
      new_contract: true,
    },
  ],
  alerts: [
    step('basic_supply', 'due', 'Basic supply by Stadtwerke Musterstadt: an expensive tariff', {
      task_key: 'utilities.basic_supply:c-basic',
      due: '2027-04-23',
      notes: 'cancel with two weeks notice',
    }),
  ],
  scan_ready: false,
  letters_ready: true,
}

describe('SwitchTimeline', () => {
  it('shows the strip, the steps, the estimate and the alert; marks a step, confirms the suggestion, applies a letter', async () => {
    const calls: { url: string; body: unknown }[] = []
    meInEnglish()
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(overview)),
      http.put('*/api/utilities/switches/:id/steps/:step', async ({ request, params }) => {
        // The RPC leaves a false «dismissed» out; the REST twin reads it as false.
        const text = await request.text()
        calls.push({ url: `mark ${params.id} ${params.step}`, body: text ? JSON.parse(text) : {} })
        return new HttpResponse(null, { status: 204 })
      }),
      http.post('*/api/utilities/switches/:id/confirm', ({ params }) => {
        calls.push({ url: `confirm ${params.id}`, body: null })
        return HttpResponse.json(overview.switches[0]?.switch)
      }),
      http.post('*/api/utilities/letters/:id/apply', async ({ request, params }) => {
        calls.push({ url: `apply ${params.id}`, body: await request.json() })
        return HttpResponse.json(overview.letters[0]?.letter)
      }),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities', locale: 'en' })
    const actions = await screen.findByTestId('utl-actions')
    expect(actions).toHaveTextContent('expensive tariff')
    expect(actions).toHaveTextContent('Stadtwerke Musterstadt: changes to the contract — 2')
    const sw = await screen.findByTestId('utl-switch')
    const strip = within(sw).getByTestId('utl-strip')
    expect(strip).toHaveTextContent('Stromdiscount Beispiel GmbH')
    expect(strip).toHaveTextContent('Stadtwerke Musterstadt')
    expect(strip).toHaveTextContent('not picked yet')
    expect(within(sw).getByTestId('utl-switch-state')).toHaveTextContent('in the basic supply')
    expect(within(sw).getByTestId('utl-next')).toHaveTextContent('Next step: Reading at the start')
    expect(within(sw).getByTestId('utl-estimate')).toHaveTextContent('≈ +€120.00')
    expect(within(sw).getByTestId('utl-step-final_bill_from')).toHaveTextContent('by 12.05.2027')
    expect(
      within(within(sw).getByTestId('utl-step-final_bill_from')).getByRole('link', {
        name: 'document',
      }),
    ).toHaveAttribute('href', '/papers/documents/d1')
    // A receivable tracks the refund: no «mark done» there.
    expect(within(sw).queryByTestId('utl-mark-refund_from')).not.toBeInTheDocument()

    await user.click(within(sw).getByTestId('utl-mark-final_bill_from'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ url: 'mark s1 final_bill_from' })
    expect(calls[0]?.body).not.toHaveProperty('dismissed', true)
    await user.click(within(sw).getByTestId('utl-switch-confirm'))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]?.url).toBe('confirm s1')

    // The letter: its fields against the contract, picked one by one, for a new contract.
    const item = within(actions)
      .getAllByRole('listitem')
      .find((li) => li.textContent?.includes('changes to the contract')) as HTMLElement
    await user.click(within(item).getByRole('button', { name: 'Review' }))
    const letter = await screen.findByTestId('utl-letter')
    expect(letter).toHaveTextContent('Basic supply')
    expect(within(letter).getByTestId('utl-diff')).toHaveTextContent('01/04/2027')
    expect(within(letter).getByTestId('utl-diff')).toHaveTextContent('€100.00')
    await user.click(within(letter).getByRole('checkbox', { name: 'Abschlag' }))
    await user.click(within(letter).getByRole('button', { name: 'New contract' }))
    await waitFor(() => expect(calls).toHaveLength(3))
    expect(calls[2]).toMatchObject({
      url: 'apply l1',
      body: { fields: ['supply_from'], target: 'new' },
    })

    // The meter's drawer names the basic supply.
    await user.click(within(screen.getByTestId('utl-list')).getByText('Electricity'))
    const drawer = await screen.findByTestId('utl-drawer')
    expect(drawer).toHaveTextContent('Grundversorgung')
  })

  it("shows each settling contract's estimate, starts the reading at the step's day and reports a failed reject", async () => {
    const via: ContractView = {
      ...basic,
      contract: { ...basic.contract, supply_to: '2027-05-04', status: 'ended' },
      estimate: {
        ...(old.estimate as NonNullable<ContractView['estimate']>),
        from: '2027-04-01',
        to: '2027-05-04',
        balance: '-35.00',
      },
    }
    const o: Overview = { ...overview, contracts: [old, via] }
    meInEnglish()
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(o)),
      http.delete('*/api/utilities/switches/:id', () =>
        HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 }),
      ),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities', locale: 'en' })
    const sw = await screen.findByTestId('utl-switch')
    const est = within(sw).getAllByTestId('utl-estimate')
    expect(est).toHaveLength(2)
    expect(est[0]).toHaveTextContent('Stromdiscount Beispiel GmbH')
    expect(est[1]).toHaveTextContent('Stadtwerke Musterstadt')
    expect(est[1]).toHaveTextContent('−€35.00')

    const reading = within(sw).getByTestId('utl-step-reading_basic')
    await user.click(within(reading).getByRole('button', { name: 'Enter reading' }))
    const form = await screen.findByTestId('utl-reading-form')
    expect(within(form).getByRole('group', { name: 'Date' })).toHaveTextContent(/12.*04.*2027/)
    await user.click(within(form).getByRole('button', { name: 'Cancel' }))

    await user.click(within(sw).getByRole('button', { name: 'Not this' }))
    expect(await within(sw).findByRole('alert')).toHaveTextContent('Failed')
  })
})
