import type { ReactNode } from 'react'
import {
  Checkbox as AriaCheckbox,
  type CheckboxProps as AriaCheckboxProps,
  Switch as AriaSwitch,
  type SwitchProps as AriaSwitchProps,
} from 'react-aria-components'
import { Icon } from '../icons.tsx'
import './Toggle.css'

export type CheckboxProps = Omit<AriaCheckboxProps, 'className' | 'style' | 'children'> & {
  // The visible label; a checkbox in a table row without one takes aria-label instead.
  children?: ReactNode
}

// A square selection checkbox (ds.css .cb), with the indeterminate state for «выбрать все».
export function Checkbox({ children, ...rest }: CheckboxProps) {
  return (
    <AriaCheckbox {...rest} className="kit-toggle-check">
      {({ isSelected, isIndeterminate }) => (
        <>
          <span className="kit-toggle-box" aria-hidden="true">
            {isIndeterminate ? (
              <Icon name="minus" size={12} />
            ) : isSelected ? (
              <Icon name="check" size={12} />
            ) : null}
          </span>
          {children}
        </>
      )}
    </AriaCheckbox>
  )
}

export type SwitchProps = Omit<AriaSwitchProps, 'className' | 'style' | 'children'> & {
  children: ReactNode
  description?: ReactNode
}

// An on/off setting that applies at once (role=switch, ds.css .switch-row): label on the left,
// the track on the right, the whole row toggles; Space toggles from the keyboard.
export function Switch({ children, description, ...rest }: SwitchProps) {
  return (
    <AriaSwitch {...rest} className="kit-toggle-switch-row">
      <span className="kit-toggle-switch-text">
        <span>{children}</span>
        {description && <span className="kit-toggle-switch-description">{description}</span>}
      </span>
      <span className="kit-toggle-track" aria-hidden="true" />
    </AriaSwitch>
  )
}
