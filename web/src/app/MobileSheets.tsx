import { Link, useLocation, useNavigate } from 'react-router'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import { Avatar } from '../ui/kit/Avatar.tsx'
import { Sheet } from '../ui/kit/Sheet.tsx'
import { useAssistant } from './assistant.tsx'
import { type Hub, hubCount, hubLabel, tabLabel } from './hubs.ts'
import { badgeText } from './MobileNav.tsx'
import { memberName, memberTone, useMe } from './me.ts'
import { useNav } from './nav.tsx'
import { QUICK_ADD, quickAddHref } from './quickAdd.ts'
import s from './Shell.module.css'
import { PrivacySwitch, ScopeControl } from './ShellControls.tsx'
import { scopeSearch, useScope } from './scope.tsx'

// The phone's sheets (MobileNav.tsx): «Ещё» with the hubs that are not on the bar and the profile,
// and quick add behind «＋».
export function MoreSheet({
  hubs,
  title,
  onOpenChange,
}: {
  hubs: readonly Hub[]
  title: string
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Sheet title={title} isOpen onOpenChange={onOpenChange}>
      <MoreList hubs={hubs} />
    </Sheet>
  )
}

export function QuickAddSheet({
  title,
  onOpenChange,
}: {
  title: string
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Sheet title={title} isOpen onOpenChange={onOpenChange}>
      {(close) => <QuickAddList onDone={close} />}
    </Sheet>
  )
}

function MoreList({ hubs }: { hubs: readonly Hub[] }) {
  const t = useT(shellMessages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const nav = useNav()
  const me = useMe()
  const name = me.data ? memberName(me.data) : t('user.unknown')
  return (
    <div className={s.moreSheet} data-testid="nav-sheet">
      <ul className={s.hubRows}>
        {hubs.map((h) => {
          const n = badgeText(hubCount(h, nav.counts))
          return (
            <li key={h.id}>
              <Link
                to={{ pathname: h.path, search: scopeSearch(scope) }}
                className={s.hubRow}
                aria-current={nav.location?.hub.id === h.id ? 'page' : undefined}
                onClick={() => nav.setSheetOpen(false)}
                data-testid={`sheet-${h.id}`}
              >
                <span className={s.hubRowIcon} data-hub={h.id}>
                  <Icon name={h.icon} />
                </span>
                <span className={s.grow}>
                  <span className={s.hubRowTitle}>{hubLabel(h.id, locale)}</span>
                  <span className={s.hubRowMeta}>
                    {h.tabs
                      .slice(0, 4)
                      .map((x) => tabLabel(x, locale))
                      .join(' · ')}
                  </span>
                </span>
                {n !== undefined && <span className={s.sheetBadge}>{n}</span>}
                <Icon name="right" size={16} />
              </Link>
            </li>
          )
        })}
      </ul>
      <section className={s.profileGroup} aria-label={t('nav.profile', { name })}>
        <div className={s.profileHead}>
          <Avatar name={name} tone={memberTone(me.data)} size="sm" />
          <span className={s.profileName}>{t('nav.profile', { name })}</span>
        </div>
        <ScopeControl block />
        <PrivacySwitch />
      </section>
    </div>
  )
}

function QuickAddList({ onDone }: { onDone: () => void }) {
  const t = useT(shellMessages)
  const navigate = useNavigate()
  const { pathname, search } = useLocation()
  const assistant = useAssistant()
  return (
    <ul className={s.hubRows} data-testid="quick-add-sheet">
      {QUICK_ADD.map((a) => (
        <li key={a.id}>
          <button
            type="button"
            className={s.hubRow}
            onClick={() => {
              onDone()
              navigate(quickAddHref(a, pathname, search))
            }}
          >
            <span className={s.hubRowIcon}>
              <Icon name={a.icon} />
            </span>
            <span className={s.hubRowTitle}>{t(`add.${a.id}`)}</span>
          </button>
        </li>
      ))}
      <li>
        <button
          type="button"
          className={s.hubRow}
          onClick={() => {
            onDone()
            assistant.ask()
          }}
        >
          <span className={s.hubRowIcon} data-hub="assistant">
            <Icon name="spark" />
          </span>
          <span className={s.hubRowTitle}>{t('add.agent')}</span>
        </button>
      </li>
    </ul>
  )
}
