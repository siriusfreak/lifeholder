import { Recurrence as Rec, RecurFrom, RecurUnit, type Task, type Template } from './queries.ts'

// A recurrence as the picker edits it: every n units, counted from the due day or from the day it
// was done. null = does not repeat.
export interface Recurrence {
  every: number
  unit: RecurUnit
  from: RecurFrom
}

export const UNITS: readonly RecurUnit[] = [
  RecurUnit.DAY,
  RecurUnit.WEEK,
  RecurUnit.MONTH,
  RecurUnit.YEAR,
]

// The presets the picker offers before "custom".
export const PRESETS = {
  weekly: { every: 1, unit: RecurUnit.WEEK },
  biweekly: { every: 2, unit: RecurUnit.WEEK },
  monthly: { every: 1, unit: RecurUnit.MONTH },
  quarterly: { every: 3, unit: RecurUnit.MONTH },
  yearly: { every: 1, unit: RecurUnit.YEAR },
} as const satisfies Record<string, { every: number; unit: RecurUnit }>
export type Preset = keyof typeof PRESETS

type Recurring = Pick<Task | Template, 'recurrence' | 'recurEvery' | 'recurUnit' | 'recurFrom'>

// recurrenceOf reads a task's (or a template's) recurrence; the server names one month monthly,
// three months quarterly and a year yearly.
export function recurrenceOf(t: Recurring): Recurrence | null {
  const from = t.recurFrom === RecurFrom.UNSPECIFIED ? RecurFrom.DUE : t.recurFrom
  switch (t.recurrence) {
    case Rec.UNSPECIFIED:
    case Rec.NONE:
      return null
    case Rec.MONTHLY:
      return { every: 1, unit: RecurUnit.MONTH, from }
    case Rec.QUARTERLY:
      return { every: 3, unit: RecurUnit.MONTH, from }
    case Rec.YEARLY:
      return { every: 1, unit: RecurUnit.YEAR, from }
  }
  return { every: t.recurEvery ?? 1, unit: t.recurUnit ?? RecurUnit.DAY, from }
}

// presetOf names r when it is one of the presets (the picker's select), else 'custom'.
export function presetOf(r: Recurrence | null): Preset | 'none' | 'custom' {
  if (!r) return 'none'
  for (const [k, p] of Object.entries(PRESETS) as [Preset, (typeof PRESETS)[Preset]][]) {
    if (p.every === r.every && p.unit === r.unit) return k
  }
  if (r.unit === RecurUnit.MONTH && r.every === 12) return 'yearly'
  return 'custom'
}

// toFields is r as the create/update fields (none switches repeating off).
export function toFields(
  r: Recurrence | null,
): { recurrence: Rec.NONE } | { recurEvery: number; recurUnit: RecurUnit; recurFrom: RecurFrom } {
  if (!r) return { recurrence: Rec.NONE }
  return { recurEvery: r.every, recurUnit: r.unit, recurFrom: r.from }
}

// validEvery reports whether n is an interval the server accepts.
export function validEvery(n: number): boolean {
  return Number.isInteger(n) && n >= 1 && n <= 999
}

// monthOf is the YYYY-MM of d (local time); shiftMonth moves a YYYY-MM by n months.
export function monthOf(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

export function shiftMonth(month: string, n: number): string {
  const [y, m] = month.split('-').map(Number)
  return monthOf(new Date(y ?? 2026, (m ?? 1) - 1 + n, 1))
}
