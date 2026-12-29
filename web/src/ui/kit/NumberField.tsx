import {
  NumberField as AriaNumberField,
  type NumberFieldProps as AriaNumberFieldProps,
  Group,
  Input,
} from 'react-aria-components'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { defined } from './props.ts'

export type NumberFieldProps = Omit<AriaNumberFieldProps, 'className' | 'style' | 'children'> &
  FieldTextProps & {
    placeholder?: string
    // A unit after the number («%», «м²», «км»).
    unit?: string
  }

// A locale-aware number: «1 234,5» in ru, «1,234.5» in en; ↑/↓ step it, the value is a number
// (NaN when empty). Percentages, areas, distances, counts. Money goes in MoneyInput instead (an
// exact decimal string, never a float).
export function NumberField({
  label,
  optional,
  description,
  errorMessage,
  placeholder,
  unit,
  ...rest
}: NumberFieldProps) {
  return (
    <AriaNumberField
      {...rest}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <Group className="kit-field-box">
        <Input className={`kit-field-inner kit-field-mono`} {...defined({ placeholder })} />
        {unit && (
          <span className="kit-field-adornment" aria-hidden="true">
            {unit}
          </span>
        )}
      </Group>
      <FieldFoot description={description} errorMessage={errorMessage} />
    </AriaNumberField>
  )
}
