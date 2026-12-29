// The schedule's RRULE subset (internal/agent/rrule.go): FREQ=DAILY|WEEKLY|MONTHLY with BYDAY,
// BYMONTHDAY (1..28, -1 the last day), BYHOUR, BYMINUTE. The editor works on When and the server
// keeps the canonical string.
export type Freq = 'DAILY' | 'WEEKLY' | 'MONTHLY'
export const DAYS = ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU'] as const
export type Day = (typeof DAYS)[number]

export interface When {
  freq: Freq
  days: Day[]
  monthDay: number
  // Minutes after midnight in the schedule's time zone.
  time: number
}

export const DEFAULT_WHEN: When = { freq: 'DAILY', days: ['MO'], monthDay: 1, time: 7 * 60 }

export function parseRRule(rule: string): When {
  const out: When = { ...DEFAULT_WHEN, days: [] }
  let hour = 7
  let minute = 0
  for (const part of rule.replace(/^RRULE:/i, '').split(';')) {
    const [k, v = ''] = part.split('=')
    switch (k?.toUpperCase()) {
      case 'FREQ':
        if (v === 'DAILY' || v === 'WEEKLY' || v === 'MONTHLY') out.freq = v
        break
      case 'BYDAY':
        out.days = v.split(',').filter((d): d is Day => (DAYS as readonly string[]).includes(d))
        break
      case 'BYMONTHDAY':
        out.monthDay = Number(v) || 1
        break
      case 'BYHOUR':
        hour = Number(v) || 0
        break
      case 'BYMINUTE':
        minute = Number(v) || 0
        break
    }
  }
  if (out.days.length === 0) out.days = ['MO']
  out.time = hour * 60 + minute
  return out
}

export function toRRule(w: When): string {
  const parts = [`FREQ=${w.freq}`]
  if (w.freq === 'WEEKLY') parts.push(`BYDAY=${DAYS.filter((d) => w.days.includes(d)).join(',')}`)
  if (w.freq === 'MONTHLY') parts.push(`BYMONTHDAY=${w.monthDay}`)
  parts.push(`BYHOUR=${Math.floor(w.time / 60)}`, `BYMINUTE=${w.time % 60}`)
  return parts.join(';')
}
