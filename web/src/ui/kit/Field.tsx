import type { ReactNode } from 'react'
import { FieldError, Label, Text } from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import './Field.css'
import { kitMessages } from './messages.ts'

// The parts every kit field repeats. They read the field's ids from React Aria's context, so the
// label names the input, the description and the error describe it.

export interface FieldTextProps {
  label?: ReactNode
  // Marks the label «необязательно» (fields are required by default in our forms' wording).
  optional?: boolean | undefined
  description?: ReactNode
  // Shown, and the field marked invalid, when set.
  errorMessage?: string | undefined
}

export function FieldLabel({
  children,
  optional,
}: {
  children: ReactNode
  optional?: boolean | undefined
}) {
  const t = useT(kitMessages)
  return (
    <Label className="kit-field-label">
      {children}
      {optional && <span className="kit-field-optional">· {t('kit.optional')}</span>}
    </Label>
  )
}

export function FieldFoot({ description, errorMessage }: FieldTextProps) {
  return (
    <>
      {description && (
        <Text slot="description" className="kit-field-description">
          {description}
        </Text>
      )}
      <FieldError className="kit-field-error">{errorMessage}</FieldError>
    </>
  )
}
