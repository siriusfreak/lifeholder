import {
  ComboBox as AriaComboBox,
  type ComboBoxProps as AriaComboBoxProps,
  Button,
  Group,
  Input,
  type Key,
} from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { disabledIds, type Option, OptionList } from './ListBox.tsx'
import { kitMessages } from './messages.ts'
import { PopoverPanel } from './Popover.tsx'
import { defined } from './props.ts'

export type ComboBoxProps<K extends Key> = Omit<
  AriaComboBoxProps<Option<K>>,
  'className' | 'style' | 'children' | 'items' | 'value' | 'onChange'
> &
  FieldTextProps & {
    options: readonly Option<K>[]
    value: K | null
    onChange: (value: K | null) => void
    placeholder?: string
    emptyText?: string
  }

// A choice from a long list, by typing (category, counterparty, account): the list filters as the
// person types; ↓ opens it, Enter picks, Esc restores the last choice.
export function ComboBox<K extends Key>({
  label,
  optional,
  description,
  errorMessage,
  options,
  value,
  onChange,
  placeholder,
  emptyText,
  ...rest
}: ComboBoxProps<K>) {
  const t = useT(kitMessages)
  return (
    <AriaComboBox
      {...rest}
      defaultItems={options}
      disabledKeys={disabledIds(options)}
      value={value}
      onChange={(k) => onChange(k as K | null)}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      allowsEmptyCollection
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <Group className="kit-field-box">
        <Input className="kit-field-inner" {...defined({ placeholder })} />
        <Button className="kit-field-trigger">
          <Icon name="chevronDown" size={16} />
        </Button>
      </Group>
      <FieldFoot description={description} errorMessage={errorMessage} />
      <PopoverPanel width="trigger">
        <OptionList<K> emptyText={emptyText ?? t('kit.empty')} />
      </PopoverPanel>
    </AriaComboBox>
  )
}
