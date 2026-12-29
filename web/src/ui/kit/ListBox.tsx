import type { Key } from 'react-aria-components'
import { ListBox, ListBoxItem } from 'react-aria-components'
import { Icon } from '../icons.tsx'
import './ListBox.css'

export interface Option<K extends Key = string> {
  id: K
  label: string
  description?: string
  isDisabled?: boolean
}

export const disabledIds = <K extends Key>(options: readonly Option<K>[]) =>
  options.filter((o) => o.isDisabled).map((o) => o.id)

// The options of a Select or ComboBox; arrow keys, Home/End and typeahead come from React Aria.
// Inside a ComboBox the (filtered) options come from the ComboBox, so `options` is left out.
export function OptionList<K extends Key>({
  options,
  emptyText,
}: {
  options?: readonly Option<K>[]
  emptyText?: string
}) {
  const own = options ? { items: options, disabledKeys: disabledIds(options) } : {}
  return (
    <ListBox<Option<K>>
      {...own}
      className="kit-list-box-list"
      renderEmptyState={() => <div className="kit-list-box-empty">{emptyText}</div>}
    >
      {(o) => (
        <ListBoxItem id={o.id} textValue={o.label} className="kit-list-box-option">
          {({ isSelected }) => (
            <>
              <span className="kit-list-box-text">
                <span>{o.label}</span>
                {o.description && <span className="kit-list-box-description">{o.description}</span>}
              </span>
              {isSelected && (
                <span className="kit-list-box-check" aria-hidden="true">
                  <Icon name="check" size={16} />
                </span>
              )}
            </>
          )}
        </ListBoxItem>
      )}
    </ListBox>
  )
}
