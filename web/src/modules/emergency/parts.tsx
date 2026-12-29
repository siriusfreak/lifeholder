import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import s from './emergency.module.css'
import { messages } from './i18n.ts'
import { type Field, FieldType, type Overview } from './queries.ts'

export type Key = MessageKey<typeof messages>
export type T = TFunction<Key>

export function partnerName(t: T, o: Overview): string {
  const names = o.partners.map((p) => p.name).filter(Boolean)
  return names.length > 0 ? names.join(', ') : t('switch.partnerFallback')
}

// useFieldText is a field's value as the printed binder shows it: dates and money formatted, a
// code by its words (per field first: doc_type «insurance» is a policy, category «insurance» a
// contract kind), a notice period with its unit.
export function useFieldText(t: T): (f: Field) => string {
  const { fmt } = useLocale()
  return (f) => {
    switch (f.type) {
      case FieldType.DATE:
        return fmt.date(f.value)
      case FieldType.MONEY: {
        const [amount, cur] = f.value.split(' ')
        return fmt.money(amount ?? f.value, cur || 'EUR')
      }
      case FieldType.ENUM: {
        for (const k of [`enum.${f.key}.${f.value}`, `enum.any.${f.value}`] as Key[]) {
          if (k in messages.ru) return t(k)
        }
        return f.value
      }
      case FieldType.NOTICE: {
        const [n, unit, monthEnd] = f.value.split(' ')
        const u = `unit.${unit}` as Key
        const parts = [n, u in messages.ru ? t(u) : unit]
        if (monthEnd) parts.push(t('unit.monthend'))
        return parts.join(' ')
      }
      default:
        return f.value
    }
  }
}

export function fieldLabel(t: T, key: string): string {
  const k = `field.${key}` as Key
  return k in messages.ru ? t(k) : key
}

export function Fields({ t, fields }: { t: T; fields: readonly Field[] }) {
  const text = useFieldText(t)
  if (fields.length === 0) return null
  return (
    <dl className={s.kv}>
      {fields.map((f) => (
        <div key={f.key}>
          <dt>{fieldLabel(t, f.key)}</dt>
          <dd>{text(f)}</dd>
        </div>
      ))}
    </dl>
  )
}

// The line under an entry's name: its first two fields.
export function useFieldsLine(t: T): (fields: readonly Field[]) => string {
  const text = useFieldText(t)
  return (fields) =>
    fields
      .filter((f) => f.key !== 'shared')
      .slice(0, 2)
      .map(text)
      .join(' · ')
}
