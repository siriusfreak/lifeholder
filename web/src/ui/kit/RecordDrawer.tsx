import { type ReactNode, useId } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Drawer, drawerMode, useViewportWidth } from '../Drawer.tsx'
import { Icon, type IconName } from '../icons.tsx'
import { IconButton } from './Button.tsx'
import { Kbd } from './Kbd.tsx'
import { kitMessages } from './messages.ts'
import { TabPanel, Tabs } from './Tabs.tsx'
import './RecordDrawer.css'

// One section of a record («Основное», «Чеки», «История»): rendered only while it is the open
// tab, so a tab's queries run when the person looks at it.
export interface RecordTab<K extends string = string> {
  id: K
  label: string
  count?: number
  // The count is something to act on (the accent badge).
  attn?: boolean
  render: () => ReactNode
}

// Moving through the list the record was opened from (J/K, the arrows in the top row).
export interface RecordNav {
  onPrev?: (() => void) | undefined
  onNext?: (() => void) | undefined
  // 0-based position in the loaded list and its length; more: the list has further pages.
  index?: number
  total?: number
  more?: boolean
}

export interface RecordDrawerProps<K extends string> {
  open: boolean
  onClose: () => void
  // What the record is («Транзакция»), shown above the title with its icon.
  kind: string
  icon?: IconName
  // The record's name; absent while it loads (status says why).
  title?: ReactNode
  // The big figure under the title (an <Amount size="xl">).
  amount?: ReactNode
  // Date, account, chips: one wrapping row under the amount.
  meta?: ReactNode
  // Who made or last changed it («Claude · утвердила Анна · 08:12»).
  byline?: ReactNode
  // Something about the whole record above its tabs (locked by a reconciliation, outside the
  // period on screen).
  notice?: ReactNode
  tabs?: readonly RecordTab<K>[]
  tab?: K
  onTabChange?: (tab: K) => void
  // Shown instead of the tabs: loading, not found.
  status?: ReactNode
  footer?: ReactNode
  nav?: RecordNav
  // More buttons in the top row, before the arrows («Спросить агента»).
  actions?: ReactNode
  returnFocusTo?: () => HTMLElement | null
  width?: number
  testId?: string
  closeTestId?: string
}

// The standard drawer of a record (PLAN §2.3 item 4, money/money-transactions.html and
// money-drawer-overlay.html): a top row with the record's kind, J/K hints and arrows; the head
// (title, amount, meta, byline); tabs in place of a long column of sections; a form footer. It is
// docked beside the page from 1280px, an overlay over a scrim below that (Esc closes it) and a
// bottom sheet on a phone (mobile/mobile-money.html). The dialog is named by the title.
export function RecordDrawer<K extends string>({
  open,
  onClose,
  kind,
  icon,
  title,
  amount,
  meta,
  byline,
  notice,
  tabs = [],
  tab,
  onTabChange,
  status,
  footer,
  nav,
  actions,
  returnFocusTo,
  width = 440,
  testId,
  closeTestId,
}: RecordDrawerProps<K>) {
  const t = useT(kitMessages)
  const titleId = useId()
  const vw = useViewportWidth()
  const mode = drawerMode(vw, 'auto')
  const phone = mode === 'sheet'
  const selected = tab ?? tabs[0]?.id
  const position =
    nav?.index !== undefined && nav.total !== undefined && nav.index >= 0
      ? t(nav.more ? 'kit.drawer.positionMore' : 'kit.drawer.position', {
          i: nav.index + 1,
          n: nav.total,
        })
      : null

  const top = (
    <div className="kit-record-drawer-top">
      <span className="kit-record-drawer-kind">
        {icon && <Icon name={icon} size={16} />}
        {kind}
      </span>
      <span className="kit-record-drawer-spacer" />
      {actions}
      {nav && (
        <>
          {!phone && <Kbd keys={['J', 'K']} />}
          {position && <span className="kit-record-drawer-position">{position}</span>}
          <IconButton
            label={t('kit.drawer.prev')}
            size="sm"
            icon={<span className="kit-record-drawer-arrow">↑</span>}
            isDisabled={!nav.onPrev}
            data-testid="record-prev"
            onPress={() => nav.onPrev?.()}
          />
          <IconButton
            label={t('kit.drawer.next')}
            size="sm"
            icon={<span className="kit-record-drawer-arrow">↓</span>}
            isDisabled={!nav.onNext}
            data-testid="record-next"
            onPress={() => nav.onNext?.()}
          />
        </>
      )}
      {mode === 'overlay' && <Kbd keys="Esc" />}
    </div>
  )

  return (
    <Drawer
      open={open}
      onClose={onClose}
      labelledBy={titleId}
      side={phone ? 'bottom' : 'right'}
      width={width}
      header={top}
      footer={footer}
      {...(returnFocusTo ? { returnFocusTo } : {})}
      {...(testId ? { testId } : {})}
      {...(closeTestId ? { closeTestId } : {})}
    >
      <div className="kit-record-drawer-head">
        <h2 id={titleId} className="kit-record-drawer-title">
          {title ?? kind}
        </h2>
        {amount && <div className="kit-record-drawer-amount">{amount}</div>}
        {meta && <div className="kit-record-drawer-meta">{meta}</div>}
        {byline && <div className="kit-record-drawer-byline">{byline}</div>}
      </div>
      {notice && <div className="kit-record-drawer-notice">{notice}</div>}
      {status ??
        (selected !== undefined && tabs.length > 0 && (
          <Tabs
            label={t('kit.drawer.tabs')}
            size="sm"
            items={tabs.map((x) => ({
              id: x.id,
              label: x.label,
              ...(x.count ? { count: x.count } : {}),
              ...(x.attn ? { attn: x.attn } : {}),
            }))}
            selectedKey={selected}
            onSelectionChange={(k) => onTabChange?.(k)}
          >
            {tabs.map((x) => (
              <TabPanel key={x.id} id={x.id}>
                <div className="kit-record-drawer-panel">{x.render()}</div>
              </TabPanel>
            ))}
          </Tabs>
        ))}
    </Drawer>
  )
}
