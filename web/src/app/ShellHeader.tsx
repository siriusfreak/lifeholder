import { lazy, type RefObject, Suspense, useLayoutEffect, useRef, useState } from 'react'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { useSearchPalette } from '../modules/search/SearchPalette.tsx'
import { Icon } from '../ui/icons.tsx'
import { Kbd } from '../ui/kit/Kbd.tsx'
import { useAssistant } from './assistant.tsx'
import { crumbs, hubLabel } from './hubs.ts'
import { useNav } from './nav.tsx'
import s from './Shell.module.css'

// React Aria's controls (menu, popover, radio group, toggle) load beside the first page, not in
// the main bundle every first load parses (scripts/bundle-budget.mjs).
const QuickAddMenu = lazy(() =>
  import('./QuickAddMenu.tsx').then((m) => ({ default: m.QuickAddMenu })),
)
const ProfileMenu = lazy(() =>
  import('./ProfileMenu.tsx').then((m) => ({ default: m.ProfileMenu })),
)
const ScopeControl = lazy(() =>
  import('./ShellControls.tsx').then((m) => ({ default: m.ScopeControl })),
)
const PrivacyButton = lazy(() =>
  import('./ShellControls.tsx').then((m) => ({ default: m.PrivacyButton })),
)

// The bar above every page (shell/shell-home.html .topbar): where you are, ⌘K search, whose data
// (the page's manifest decides: the Мои / Общие / Все switcher, a fixed «Только мои», or nothing),
// the privacy mask, the assistant, quick add and the profile menu. On a phone (≤760px) it is one
// row of at most 56px: the hub's name, search, the assistant and the profile, which then also
// holds the scope and the mask; quick add is the bottom bar's «＋». Narrower on a desktop (a
// docked Помощник or record panel takes the column's right side, or a small window), it gives up
// room in steps instead of squeezing the place's name (Shell.module.css, @container topbar).

export function ShellHeader() {
  const t = useT(shellMessages)
  const { locale } = useLocale()
  const nav = useNav()
  const palette = useSearchPalette()
  const assistant = useAssistant()
  const parts = nav.location ? crumbs(nav.location, locale) : []
  const title = nav.location ? hubLabel(nav.location.hub.id, locale) : t('app.name')
  const spacer = useRef<HTMLSpanElement>(null)
  return (
    <header className={s.topbar} data-testid="shell-header">
      <div className={s.bar}>
        <Crumbs parts={parts} label={t('header.crumbs')} spacer={spacer} />
        <h1 className={s.mobileTitle}>{title}</h1>
        <span ref={spacer} className={s.spacer} />
        <button
          type="button"
          className={s.search}
          aria-haspopup="dialog"
          // Names it by what it shows (WCAG 2.5.3), the same when only the icon is left.
          aria-label={`${t('header.searchAgent')} ⌘K`}
          aria-keyshortcuts="Meta+K Control+K"
          onClick={() => palette.open()}
          data-testid="search-open"
        >
          <Icon name="search" size={16} />
          <span className={s.searchText}>{t('header.searchAgent')}</span>
          <span className={s.searchKbd}>
            <Kbd keys="⌘K" />
          </span>
        </button>
        <span className={s.desktopOnly}>
          <Suspense fallback={null}>
            <ScopeControl />
            <PrivacyButton />
          </Suspense>
        </span>
        <button
          type="button"
          className={s.iconBtn}
          aria-label={`${t('header.assistant')} ⌘J`}
          title={`${t('header.assistant')} ⌘J`}
          onClick={() => assistant.ask()}
        >
          <Icon name="spark" />
        </button>
        <span className={`${s.desktopOnly} ${s.add}`}>
          <Suspense fallback={null}>
            <QuickAddMenu />
          </Suspense>
        </span>
        <Suspense fallback={<span className={s.avatarSlot} />}>
          <ProfileMenu />
        </Suspense>
      </div>
    </header>
  )
}

// Where you are: «Хаб › Раздел › Страница». When the whole trail does not fit (a docked drawer
// leaves the header narrow), the sections in the middle fold into «…», whose tooltip names them,
// so the hub and the page keep their names instead of each being cut to a letter or two; when even
// that does not fit, the hub folds in too and the page's name stays. Whether a step fits is
// measured on a hidden copy of the whole trail against the crumbs' own width plus the free space
// after them (the spacer), which does not depend on the fold, so the fold cannot flicker. Below
// 600px of header only the page's name is left (Shell.module.css).
function Crumbs({
  parts,
  label,
  spacer,
}: {
  parts: string[]
  label: string
  spacer: RefObject<HTMLSpanElement | null>
}) {
  const navRef = useRef<HTMLElement>(null)
  const probe = useRef<HTMLSpanElement>(null)
  const [level, setLevel] = useState<FoldLevel>(0)
  const foldable = parts.length > 1
  useLayoutEffect(() => {
    const el = navRef.current
    const whole = probe.current
    if (!foldable || !el || !whole) {
      setLevel(0)
      return
    }
    const measure = () => {
      const room =
        el.getBoundingClientRect().width + (spacer.current?.getBoundingClientRect().width ?? 0)
      const boxes = Array.from(whole.children).map((c) => c.getBoundingClientRect().width)
      const fold = boxes.pop() ?? 0
      setLevel(
        foldLevel(boxes, fold, Number.parseFloat(getComputedStyle(whole).columnGap) || 0, room),
      )
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    // The room changes the crumbs' or the spacer's width (a docked drawer, the lazy controls
    // coming in), a new place the probe's.
    const ro = new ResizeObserver(measure)
    for (const box of [el, spacer.current, whole]) if (box) ro.observe(box)
    return () => ro.disconnect()
  }, [foldable, spacer])
  const shown = foldCrumbs(parts, level)
  return (
    <nav ref={navRef} className={s.crumbs} aria-label={label}>
      {shown.map((c, i) =>
        i === shown.length - 1 ? (
          <b key={c.key} aria-current="page" title={c.names[0]}>
            {c.names[0]}
          </b>
        ) : c.fold ? (
          <span key={c.key} className={`${s.crumb} ${s.crumbFold}`}>
            <span className={s.crumbText} title={c.names.join(' › ')} data-testid="crumbs-fold">
              <span aria-hidden="true">…</span>
              <span className="visually-hidden">{c.names.join(' › ')}</span>
            </span>
            <Icon name="right" size={14} />
          </span>
        ) : (
          <span key={c.key} className={s.crumb}>
            <span className={s.crumbText} title={c.names[0]}>
              {c.names[0]}
            </span>
            <Icon name="right" size={14} />
          </span>
        ),
      )}
      {foldable && (
        <span ref={probe} className={s.crumbsProbe} aria-hidden="true">
          {/* The text as CSS content: measured, and no second copy for search or a test to find.
              Every crumb but the page with its chevron, then a sample «…» crumb. */}
          {parts.map((p, i) => (
            <span key={p} className={s.crumb} data-text={p} data-current={i === parts.length - 1}>
              {i < parts.length - 1 && <Icon name="right" size={14} />}
            </span>
          ))}
          <span className={s.crumb} data-text="…">
            <Icon name="right" size={14} />
          </span>
        </span>
      )}
    </nav>
  )
}

// 0: the whole trail; 1: the sections between the hub and the page folded into «…»; 2: all but
// the page folded.
export type FoldLevel = 0 | 1 | 2

// foldLevel picks the least folding that fits the room: widths are the crumbs' own (each with its
// chevron but the last), fold the «…» crumb's, gap the space between two crumbs.
export function foldLevel(widths: number[], fold: number, gap: number, room: number): FoldLevel {
  const n = widths.length
  const sum = (xs: number[]) => xs.reduce((a, b) => a + b, 0) + gap * Math.max(xs.length - 1, 0)
  const page = widths.at(-1) ?? 0
  const fits = (w: number) => w <= room + 0.5
  if (n < 2 || fits(sum(widths))) return 0
  if (n > 2 && fits(sum([widths[0] ?? 0, fold, page]))) return 1
  return 2
}

// foldCrumbs groups the trail as shown: each entry one crumb, a «…» one (fold) with the names it
// hides.
export interface ShownCrumb {
  key: string
  names: string[]
  fold: boolean
}

export function foldCrumbs(parts: string[], level: FoldLevel): ShownCrumb[] {
  const one = (p: string): ShownCrumb => ({ key: p, names: [p], fold: false })
  const many = (names: string[]): ShownCrumb => ({ key: '…', names, fold: true })
  const page = parts.at(-1)
  if (page === undefined) return []
  if (level === 0 || parts.length < 2) return parts.map(one)
  if (level === 1 && parts.length > 2)
    return [one(parts[0] as string), many(parts.slice(1, -1)), one(page)]
  return [many(parts.slice(0, -1)), one(page)]
}
