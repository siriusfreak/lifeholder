import { useState } from 'react'
import { NumberField } from '../../ui/kit/NumberField.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { RecurFrom, RecurUnit, unitName } from './queries.ts'
import { PRESETS, type Preset, presetOf, type Recurrence, UNITS, validEvery } from './recurrence.ts'
import type { T } from './rows.ts'
import s from './tasks.module.css'

const PRESET_KEYS = Object.keys(PRESETS) as Preset[]
type Choice = Preset | 'none' | 'custom'
type UnitName = (typeof unitName)[RecurUnit]

// describeRecurrence is r in words ("every 2 weeks · after done").
export function describeRecurrence(t: T, r: Recurrence): string {
  const base =
    r.every === 1
      ? t(`recur.text1.${unitName[r.unit]}`)
      : t(`recur.text.${unitName[r.unit]}`, { n: r.every })
  return r.from === RecurFrom.COMPLETION ? `${base} · ${t('recur.text.fromCompletion')}` : base
}

// RecurrencePicker edits a recurrence in a form: a preset or «every N days/weeks/months/years»,
// counted from the planned day or from when it was done. null = does not repeat.
export function RecurrencePicker({
  t,
  value,
  onChange,
  testId = 'recur',
}: {
  t: T
  value: Recurrence | null
  onChange: (r: Recurrence | null) => void
  testId?: string
}) {
  const preset = presetOf(value)
  // Custom stays open while the person types even when the numbers happen to match a preset.
  const [custom, setCustom] = useState(preset === 'custom')
  const shown: Choice = custom ? 'custom' : preset
  const from: RecurFrom = value?.from ?? RecurFrom.DUE
  const [every, setEvery] = useState(value?.every ?? 1)
  const invalid = shown === 'custom' && !validEvery(every)

  const pick = (p: Choice) => {
    if (p === 'none') {
      setCustom(false)
      onChange(null)
      return
    }
    if (p === 'custom') {
      setCustom(true)
      const r = value ?? { every: 1, unit: RecurUnit.WEEK, from }
      setEvery(r.every)
      onChange(r)
      return
    }
    setCustom(false)
    const ps = PRESETS[p]
    setEvery(ps.every)
    onChange({ every: ps.every, unit: ps.unit, from })
  }

  return (
    <div className={s.recur} data-testid={testId}>
      <Select<Choice>
        label={t('recur.label')}
        value={shown}
        onChange={(v) => v && pick(v)}
        options={[
          { id: 'none', label: t('recur.none') },
          ...PRESET_KEYS.map((k) => ({ id: k, label: t(`recur.${k}`) })),
          { id: 'custom', label: t('recur.custom') },
        ]}
        data-testid={`${testId}-preset`}
      />
      {shown === 'custom' && value && (
        <div className={s.recurRow}>
          <NumberField
            label={t('recur.every')}
            value={every}
            minValue={1}
            maxValue={999}
            step={1}
            onChange={(n) => {
              setEvery(n)
              if (validEvery(n)) onChange({ ...value, every: n })
            }}
            {...(invalid ? { errorMessage: t('recur.invalid') } : {})}
            data-testid={`${testId}-every`}
          />
          <Select<UnitName>
            label={t('recur.unitLabel')}
            value={unitName[value.unit]}
            onChange={(v) => {
              const unit = UNITS.find((u) => unitName[u] === v)
              if (unit !== undefined) onChange({ ...value, unit })
            }}
            options={UNITS.map((u) => ({
              id: unitName[u],
              label: t(`recur.unit.${unitName[u]}`),
            }))}
            data-testid={`${testId}-unit`}
          />
        </div>
      )}
      {value && (
        <Select<'due' | 'completion'>
          label={t('recur.fromLabel')}
          value={from === RecurFrom.COMPLETION ? 'completion' : 'due'}
          onChange={(v) =>
            v &&
            onChange({
              ...value,
              from: v === 'completion' ? RecurFrom.COMPLETION : RecurFrom.DUE,
            })
          }
          options={[
            { id: 'due', label: t('recur.from.due') },
            { id: 'completion', label: t('recur.from.completion') },
          ]}
          data-testid={`${testId}-from`}
        />
      )}
    </div>
  )
}
