import type { ReactNode } from 'react'
import { Radio, RadioGroup } from 'react-aria-components'
import './SegmentedControl.css'

export interface Segment<V extends string> {
  value: V
  label: ReactNode
  // An icon-only segment needs its name here.
  'aria-label'?: string
  icon?: ReactNode
  count?: number
  isDisabled?: boolean
  testId?: string
}

export interface SegmentedControlProps<V extends string> {
  // The group's accessible name («Период», «Чьи»): the segments are radios in it.
  label: string
  options: readonly Segment<V>[]
  value: V
  onChange: (value: V) => void
  size?: 'sm' | 'md'
  block?: boolean
  isDisabled?: boolean
  testId?: string
}

// One of a few views or modes (ds.css .seg): a radio group, so ←/→ move and select, Tab leaves
// the group. Mine/shared/all, density, a chart's range.
export function SegmentedControl<V extends string>({
  label,
  options,
  value,
  onChange,
  size = 'md',
  block,
  isDisabled,
  testId,
}: SegmentedControlProps<V>) {
  return (
    <RadioGroup
      aria-label={label}
      orientation="horizontal"
      value={value}
      onChange={(v) => onChange(v as V)}
      {...(isDisabled === undefined ? {} : { isDisabled })}
      className="kit-segmented-control-group"
      data-size={size}
      data-block={block ? '' : undefined}
      {...(testId ? { 'data-testid': testId } : {})}
    >
      {options.map((o) => (
        <Radio
          key={o.value}
          value={o.value}
          {...(o['aria-label'] ? { 'aria-label': o['aria-label'] } : {})}
          {...(o.isDisabled === undefined ? {} : { isDisabled: o.isDisabled })}
          className="kit-segmented-control-option"
          {...(o.testId ? { 'data-testid': o.testId } : {})}
        >
          {o.icon && <span aria-hidden="true">{o.icon}</span>}
          {o.label}
          {o.count !== undefined && <span className="kit-segmented-control-count">{o.count}</span>}
        </Radio>
      ))}
    </RadioGroup>
  )
}
