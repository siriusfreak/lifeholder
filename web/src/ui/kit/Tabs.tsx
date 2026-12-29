import { type ReactNode, useRef } from 'react'
import {
  TabPanel as AriaTabPanel,
  type TabPanelProps as AriaTabPanelProps,
  Tabs as AriaTabs,
  type Key,
  Tab,
  TabList,
} from 'react-aria-components'
import './Tabs.css'
import { TabCount as Count } from './SectionTabs.tsx'
import { useScrollHint } from './scrollHint.ts'

export interface TabItem<K extends Key = string> {
  id: K
  label: ReactNode
  count?: number
  // The count is something to act on: the filled accent badge.
  attn?: boolean
  isDisabled?: boolean
}

export interface TabsProps<K extends Key> {
  // The tab list's accessible name.
  label: string
  items: readonly TabItem<K>[]
  selectedKey: K
  onSelectionChange: (key: K) => void
  size?: 'sm' | 'md'
  // Actions at the right end of the bar («Настроить»).
  end?: ReactNode
  // <TabPanel id=…> for each item.
  children: ReactNode
}

// Views inside one page or drawer (role=tablist): ←/→ move between tabs and select them, Tab goes
// to the panel. Hub sections that are routes use SectionTabs (SectionTabs.tsx).
export function Tabs<K extends Key>({
  label,
  items,
  selectedKey,
  onSelectionChange,
  size = 'md',
  end,
  children,
}: TabsProps<K>) {
  const disabled = items.filter((i) => i.isDisabled).map((i) => i.id)
  const bar = useRef<HTMLDivElement>(null)
  useScrollHint(bar, '.kit-tabs-list', items.length)
  return (
    <AriaTabs
      selectedKey={selectedKey}
      onSelectionChange={(k) => onSelectionChange(k as K)}
      disabledKeys={disabled}
    >
      <div className="kit-tabs-bar" data-size={size} ref={bar}>
        <TabList aria-label={label} items={items} className="kit-tabs-list">
          {(item) => (
            <Tab id={item.id} className="kit-tabs-tab">
              {item.label}
              <Count n={item.count} attn={item.attn} />
            </Tab>
          )}
        </TabList>
        {end && <div className="kit-tabs-end">{end}</div>}
      </div>
      {children}
    </AriaTabs>
  )
}

export type TabPanelProps = Omit<AriaTabPanelProps, 'className' | 'style'>

export function TabPanel(props: TabPanelProps) {
  return <AriaTabPanel {...props} className="kit-tabs-panel" />
}
