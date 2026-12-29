import {
  Select as AriaSelect,
  type SelectProps as AriaSelectProps,
  Button,
  type Key,
  SelectValue,
} from 'react-aria-components'
import { Icon } from '../icons.tsx'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { disabledIds, type Option, OptionList } from './ListBox.tsx'
import { PopoverPanel } from './Popover.tsx'

export type SelectProps<K extends Key> = Omit<
  AriaSelectProps<Option<K>>,
  'className' | 'style' | 'children' | 'items' | 'value' | 'onChange' | 'selectionMode'
> &
  FieldTextProps & {
    options: readonly Option<K>[]
    value: K | null
    onChange: (value: K | null) => void
  }

// One choice from a short fixed list, in a popover listbox (ds.css .select). Space/Enter/↓ open
// it, typing jumps to an option, Esc closes it and focus stays on the button.
export function Select<K extends Key>({
  label,
  optional,
  description,
  errorMessage,
  options,
  value,
  onChange,
  ...rest
}: SelectProps<K>) {
  return (
    <AriaSelect
      {...rest}
      value={value}
      disabledKeys={disabledIds(options)}
      onChange={(k) => onChange(k as K | null)}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <Button className="kit-field-box">
        <SelectValue className="kit-field-value">
          {({ selectedText, isPlaceholder, defaultChildren }) =>
            isPlaceholder ? (
              <span className="kit-field-placeholder">{defaultChildren}</span>
            ) : (
              (selectedText ?? defaultChildren)
            )
          }
        </SelectValue>
        <span className="kit-field-adornment" aria-hidden="true">
          <Icon name="chevronDown" size={16} />
        </span>
      </Button>
      <FieldFoot description={description} errorMessage={errorMessage} />
      <PopoverPanel width="trigger">
        <OptionList options={options} />
      </PopoverPanel>
    </AriaSelect>
  )
}
