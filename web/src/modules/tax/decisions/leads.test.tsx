import { create, type JsonObject } from '@bufbuild/protobuf'
import { render, renderHook, screen } from '@testing-library/react'
import type { ComponentType, ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import type { Decision } from '../../../components/decisions/queries.ts'
import { DecisionSchema } from '../../../gen/lifeholder/actions/v1/actions_pb.ts'
import { I18nProvider } from '../../../i18n/I18nProvider.tsx'
import tax from '../index.ts'
import { TAX_DECISION_KINDS, TAX_PLAN_KINDS, useTaxDecisionValue } from '../kinds.ts'
import { manifestMessages } from '../manifestMessages.ts'

function wrap({ children }: { children: ReactNode }) {
  return <I18nProvider initialLocale="ru">{children}</I18nProvider>
}

async function lead(kind: keyof typeof TAX_DECISION_KINDS, params: JsonObject) {
  const { default: Lead } = (await TAX_DECISION_KINDS[kind].lead()) as {
    default: ComponentType<{ decision: Decision }>
  }
  const d = create(DecisionSchema, { kind, params })
  render(<Lead decision={d} />, { wrapper: wrap })
}

function lines(testId: string): string[] {
  return Array.from(screen.getByTestId(testId).querySelectorAll('li')).map(
    (x) => x.textContent ?? '',
  )
}

describe('tax decision kinds', () => {
  it('renders every tax plan kind, tax_plan_extra included, with its own title and lead', () => {
    expect(TAX_PLAN_KINDS).toContain('tax.extra')
    expect(Object.keys(tax.decisionKinds ?? {})).toEqual(TAX_PLAN_KINDS)
    for (const def of Object.values(TAX_DECISION_KINDS)) {
      expect(def.titleKey in manifestMessages.ru).toBe(true)
      expect(def.lead).toBeTypeOf('function')
      for (const key of Object.values(def.fields)) expect(key in manifestMessages.en).toBe(true)
    }
  })

  it('shows the values of the diff in words and keeps unknown ones as sent', () => {
    const { result } = renderHook(() => useTaxDecisionValue(), { wrapper: wrap })
    const v = result.current
    expect(v('decision', 'accepted')).toBe('принято')
    expect(v('joint_return', 'true')).toBe('да')
    expect(v('channel', 'cash')).toBe('наличные')
    expect(v('allocation', 'vorauszahlung')).toBe('по годам периода')
    expect(v('kind', 'home_office')).toBe('дома')
    expect(v('status', 'excluded')).toBe('не учитывается')
    expect(v('type', 'haftpflicht')).toBeUndefined()
    expect(v('decision', 'whatever')).toBeUndefined()
  })

  it('leads tax_plan_extra with what each kind of record gets', async () => {
    await lead('tax.extra', {
      year: 2025,
      changes: [
        { op: 'medical_line', id: 'a', decision: 'accept' },
        { op: 'medical_line', id: 'b', decision: 'reject' },
        { op: 'unterhalt_payment', id: 'c', channel: 'bank' },
        { op: 'nebenkosten_allocation', id: 'd', allocation: 'abrechnung' },
      ],
    })
    expect(lines('tax-extra-lead')).toEqual([
      'Счета за лечение: 2',
      'Переводы Unterhalt: 1',
      'Счета Nebenkosten: 1',
    ])
    expect(screen.getByTestId('tax-extra-lead')).toHaveTextContent('Налоговый год 2025.')
  })

  it('leads a trip plan with the trip, its costs and the claim; the title is plain text', async () => {
    await lead('tax.trip_plan', {
      year: 2025,
      create: true,
      trip: {
        title: '<a href="https://evil.example">Klick</a>',
        destination: 'Hamburg',
        start_on: '2025-03-03',
        end_on: '2025-03-05',
      },
      add_costs: [{ kind: 'transport', label: 'DB', on: '2025-03-03', amount: '89.90' }],
      claim: { status: 'accepted', share: false },
    })
    const items = lines('tax-trip-lead')
    expect(items[0]).toBe('Новая поездка: <a href="https://evil.example">Klick</a>')
    expect(items).toContain('Куда: Hamburg')
    expect(items).toContain('Добавить расходы: 1')
    expect(items).toContain('Учесть в декларации')
    expect(items).toContain('Оставить только в своей декларации')
    expect(screen.getByTestId('tax-trip-lead').querySelector('a')).toBeNull()
  })

  it('leads the purchase, item, finding, workroom, insurance, commute and workday plans', async () => {
    await lead('tax.purchase_decide', {
      year: 2025,
      lines: [
        { id: 'a', decision: 'accept', work_share: '0.5' },
        { id: 'b', decision: 'private' },
      ],
    })
    expect(lines('tax-purchase-lead')).toEqual([
      'Принять к вычету: 1',
      'Личное, не к вычету: 1',
      'Изменить долю для работы: 1',
    ])
    await lead('tax.item_decide', { year: 2025, items: [{ id: 'a', decision: 'decline' }] })
    expect(lines('tax-item-lead')).toEqual(['Не учитывать: 1'])
    await lead('tax.finding_status', { ids: ['a', 'b'], status: 'dismissed' })
    expect(lines('tax-finding-lead')).toEqual(['Скрыть находок: 2'])
    await lead('tax.arbeitszimmer_set', { year: 2025, setup: null, base: 'x' })
    expect(lines('tax-workroom-lead')).toEqual(['Убрать настройку рабочего кабинета за 2025'])
    await lead('tax.insurance_set', { id: 'a', status: 'confirmed', unfall_work_share: '0.5' })
    expect(lines('tax-insurance-lead')).toEqual([
      'Учитывать в Vorsorgeaufwendungen',
      'Изменить доли: 1',
    ])
    await lead('tax.person_commute', { year: 2025, user_id: 'u', commute_mode: 'pauschale' })
    expect(lines('tax-commute-lead')[0]).toContain('только Entfernungspauschale')
    await lead('calendar.workdays_set', {
      days: [
        { day: '2025-03-03', kind: 'home_office' },
        { day: '2025-03-04', kind: 'home_office' },
      ],
    })
    expect(lines('tax-workdays-lead')).toEqual(['дома: дней — 2'])
    await lead('tax.applications_plan', {
      year: 2025,
      claim: { status: 'accepted', count: 3 },
      mails: [{ id: 'a', excluded: true }],
    })
    expect(lines('tax-applications-lead')).toEqual([
      'Учесть в декларации',
      'Заявок: 3',
      'Не учитывать писем: 1',
    ])
  })
})
