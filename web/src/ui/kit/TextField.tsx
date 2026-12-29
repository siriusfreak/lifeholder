import type { ReactNode } from 'react'
import {
  TextField as AriaTextField,
  type TextFieldProps as AriaTextFieldProps,
  Group,
  Input,
  TextArea,
} from 'react-aria-components'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { defined } from './props.ts'

export type TextFieldProps = Omit<AriaTextFieldProps, 'className' | 'style' | 'children'> &
  FieldTextProps & {
    placeholder?: string
    multiline?: boolean
    rows?: number
    // An icon or a unit inside the box (search glass, «м²»).
    start?: ReactNode
    end?: ReactNode
    mono?: boolean
  }

// A labelled text input or textarea with a description and an error under it.
export function TextField({
  label,
  optional,
  description,
  errorMessage,
  placeholder,
  multiline,
  rows,
  start,
  end,
  mono,
  ...rest
}: TextFieldProps) {
  const inputClass = mono ? `kit-field-inner kit-field-mono` : 'kit-field-inner'
  return (
    <AriaTextField
      {...rest}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      {multiline ? (
        <TextArea
          className={`kit-field-box kit-field-textarea`}
          {...defined({ placeholder })}
          {...(rows === undefined ? {} : { rows })}
        />
      ) : start || end ? (
        <Group className="kit-field-box">
          {start && <span className="kit-field-adornment">{start}</span>}
          <Input className={inputClass} {...defined({ placeholder })} />
          {end && <span className="kit-field-adornment">{end}</span>}
        </Group>
      ) : (
        <Input
          className={mono ? `kit-field-box kit-field-mono` : 'kit-field-box'}
          {...defined({ placeholder })}
        />
      )}
      <FieldFoot description={description} errorMessage={errorMessage} />
    </AriaTextField>
  )
}
