import { useQuery } from '@connectrpc/connect-query'
import { PlanLead, paramList, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { messages } from '../i18n.ts'
import { kindName, meterRows, UtilityService, unitName } from '../queries.ts'

// utilities.reading's lead: each planned reading with its meter, day and value, and how far it is
// from the meter's previous reading (a wrong digit shows as a jump). The meters come from the page's
// own overview (one query, shared with «Коммуналка»); a meter not loaded is named generically.
export function ReadingLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const q = useQuery(UtilityService.method.getUtilities, {})
  const rows = q.data ? meterRows(q.data) : []
  const items = paramList(d.params?.readings).map((r) => {
    const row = rows.find((x) => x.id === paramStr(r.meter_id))
    const meter = row
      ? `${t(`kind.${kindName(row.kind)}`)}${row.number ? ` · ${row.number}` : ''}`
      : t('decision.lead.meter')
    const day = paramStr(r.read_on)
    const date = fmt.date(`${day}T12:00:00`)
    if (paramStr(r.op) === 'remove') return t('decision.lead.remove', { meter, date })
    const unit = row ? t(`unit.${unitName(row.unit)}`) : ''
    const value = Number(paramStr(r.value))
    const line = t('decision.lead.set', { meter, date, value: fmt.number(value), unit })
    const prev = row?.readings.filter((x) => x.readOn < day).at(-1)
    if (!prev) return line
    const delta = value - Number(prev.value)
    return `${line} · ${t('decision.lead.since', {
      delta: `${delta >= 0 ? '+' : ''}${fmt.number(delta)}`,
      unit,
      date: fmt.date(`${prev.readOn}T12:00:00`),
    })}`
  })
  return <PlanLead label={t('decision.lead.label')} items={items} testId="reading-lead" />
}
