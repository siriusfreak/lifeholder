import { lazy, Suspense, useState } from 'react'
import { Link } from 'react-router'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import {
  type Hub,
  hubCount,
  hubLabel,
  type NavCountValue,
  PRIMARY_MOBILE,
  rollupCount,
} from './hubs.ts'
import { useNav } from './nav.tsx'
import s from './Shell.module.css'
import { scopeSearch, useScope } from './scope.tsx'

// The sheets (React Aria's modal) load when one opens.
const MoreSheet = lazy(() => import('./MobileSheets.tsx').then((m) => ({ default: m.MoreSheet })))
const QuickAddSheet = lazy(() =>
  import('./MobileSheets.tsx').then((m) => ({ default: m.QuickAddSheet })),
)

// BADGE_MAX is the largest count a bottom-bar badge spells out; above it the badge says «99+»
// (a 5-digit unread-mail count overflowed the small badge). The sheet shows the exact numbers.
const BADGE_MAX = 99

export function badgeText(v: NavCountValue): string | undefined {
  if (v === undefined || v === 0 || v === '') return undefined
  const n = typeof v === 'number' ? v : Number.parseInt(v, 10)
  if (Number.isFinite(n) && n > BADGE_MAX) return `${BADGE_MAX}+`
  return String(v)
}

// Phones (≤760px, PLAN §2.5, mobile/mobile-home.html .bnav): Главная · Входящие · ＋ · Деньги ·
// Ещё, with fixed labels. ＋ opens quick add, «Ещё» a sheet with the other hubs and the profile
// (whose data, the mask, the theme). Hidden on wider screens, where the sidebar does the job.
export function MobileNav() {
  const t = useT(shellMessages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const nav = useNav()
  const [addOpen, setAddOpen] = useState(false)
  const primary = PRIMARY_MOBILE.flatMap((id) => nav.hubs.find((h) => h.id === id) ?? [])
  const rest = nav.hubs.filter((h) => !PRIMARY_MOBILE.includes(h.id))
  const here = nav.location?.hub.id
  const moreCurrent = here !== undefined && !PRIMARY_MOBILE.includes(here)
  const moreCount = badgeText(rollupCount(rest.map((h) => hubCount(h, nav.counts))))
  const pending = rest.filter((h) => badgeText(hubCount(h, nav.counts)) !== undefined)
  // A title tooltip never shows on a touch screen, so the button's name says where the «Ещё»
  // badge comes from («Ещё: Обязательства 3 · Бумаги и дела 4»).
  const moreDetail = pending
    .map((h) => `${hubLabel(h.id, locale)} ${hubCount(h, nav.counts)}`)
    .join(' · ')
  const link = (h: Hub) => (
    <Link
      key={h.id}
      to={{ pathname: h.path, search: scopeSearch(scope) }}
      aria-current={here === h.id ? 'page' : undefined}
      className={s.bnavItem}
      data-testid={`tab-${h.id}`}
    >
      <Icon name={h.icon} size={22} />
      {hubLabel(h.id, locale)}
      {badgeText(hubCount(h, nav.counts)) !== undefined && (
        <span className={s.bnavBadge}>{badgeText(hubCount(h, nav.counts))}</span>
      )}
    </Link>
  )
  const [home, inbox, money] = [0, 1, 2].map((i) => primary[i])
  return (
    <>
      <nav className={s.bnav} aria-label={t('nav.primary')} data-testid="tabbar">
        {home && link(home)}
        {inbox && link(inbox)}
        <button
          type="button"
          className={s.bnavItem}
          aria-label={t('nav.capture')}
          aria-haspopup="dialog"
          onClick={() => setAddOpen(true)}
          data-testid="tab-add"
        >
          <span className={s.bnavPlus}>
            <Icon name="plus" size={22} />
          </span>
        </button>
        {money && link(money)}
        <button
          type="button"
          className={s.bnavItem}
          aria-current={moreCurrent ? 'page' : undefined}
          aria-haspopup="dialog"
          aria-expanded={nav.sheetOpen}
          aria-label={moreDetail ? `${t('nav.more')}: ${moreDetail}` : undefined}
          onClick={() => nav.setSheetOpen(true)}
          data-testid="tab-more"
        >
          <Icon name="menu" size={22} />
          {t('nav.more')}
          {moreCount !== undefined && <span className={s.bnavBadge}>{moreCount}</span>}
        </button>
      </nav>
      {(nav.sheetOpen || addOpen) && (
        <Suspense fallback={null}>
          {nav.sheetOpen && (
            <MoreSheet hubs={rest} onOpenChange={nav.setSheetOpen} title={t('nav.moreTitle')} />
          )}
          {addOpen && <QuickAddSheet onOpenChange={setAddOpen} title={t('add.label')} />}
        </Suspense>
      )}
    </>
  )
}
