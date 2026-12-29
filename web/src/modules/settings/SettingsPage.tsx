import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Link, Navigate, useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { messages } from './i18n.ts'
import {
  AssistantSection,
  ChangesSection,
  ConnectionsSection,
  DataSection,
  HouseholdSection,
  NotificationsBody,
  ProfileSection,
  ScreenSection,
  type SectionProps,
} from './SettingsSections.tsx'
import { isSection, MOVED, SECTION_ICON, SECTIONS, type SectionId, sectionOf } from './sections.ts'
import s from './settings.module.css'

const BODY: Readonly<Record<SectionId, (p: SectionProps) => ReactNode>> = {
  profile: ProfileSection,
  household: HouseholdSection,
  connections: ConnectionsSection,
  notifications: NotificationsBody,
  assistant: AssistantSection,
  screen: ScreenSection,
  changes: ChangesSection,
  data: DataSection,
}

// How long a deep link's section is kept at the top while the page settles, and the inputs that
// hand the scroll back to the person.
const SETTLE_MS = 8000
const USER_SCROLL = ['wheel', 'touchstart', 'keydown', 'pointerdown'] as const

// «Система → Настройки» (agents/settings.html): the sections as cards under one another with a
// sticky table of contents at the left; each has an anchor (#household) and a deep link
// (?section=household) that scrolls to it. On a phone the same page is a list of the sections and
// one section at a time (?section=… is the detail). Theme and language live only in the profile
// menu, agents and tokens in «Система → Агенты», redaction in «Что видели модели»: their old deep
// links go there.
export function SettingsPage() {
  const t = useT(messages)
  const [params] = useSearchParams()
  const { hash } = useLocation()
  const navigate = useNavigate()
  const wanted = sectionOf(params, hash)
  const moved = wanted ? MOVED[wanted] : undefined
  const current = wanted && isSection(wanted) ? wanted : undefined
  const [active, setActive] = useState<SectionId>(current ?? 'profile')
  const sectionsRef = useRef<HTMLDivElement>(null)
  // A deep link's section stays marked while the page settles (cards that load push the others
  // around); the reading position takes over after that.
  const pinnedUntil = useRef(0)

  useEffect(() => {
    if (moved) navigate(moved, { replace: true })
  }, [moved, navigate])

  // A deep link (or a TOC click) brings its section to the top, and keeps it there while the
  // sections above load their data and change height (a scroll made once, before they loaded,
  // landed on the wrong section): every resize of the sections anchors it again, until the person
  // scrolls, types or taps, or the page has settled.
  useEffect(() => {
    if (!current) return
    setActive(current)
    const anchor = () => {
      pinnedUntil.current = Date.now() + 1500
      document.getElementById(current)?.scrollIntoView?.({ block: 'start' })
    }
    const frame = requestAnimationFrame(anchor)
    const root = sectionsRef.current
    if (!root || typeof ResizeObserver === 'undefined') return () => cancelAnimationFrame(frame)
    const ro = new ResizeObserver(anchor)
    ro.observe(root)
    const stop = () => {
      ro.disconnect()
      for (const e of USER_SCROLL) window.removeEventListener(e, stop)
    }
    for (const e of USER_SCROLL) window.addEventListener(e, stop, { passive: true })
    const settle = setTimeout(stop, SETTLE_MS)
    return () => {
      cancelAnimationFrame(frame)
      clearTimeout(settle)
      stop()
    }
  }, [current])

  // The TOC follows the section being read.
  useEffect(() => {
    const root = sectionsRef.current
    if (!root || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      (entries) => {
        const top = entries
          .filter((e) => e.isIntersecting)
          .sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top)[0]
        const id = top?.target.id
        if (id && isSection(id) && Date.now() >= pinnedUntil.current) setActive(id)
      },
      { rootMargin: '0px 0px -70% 0px' },
    )
    for (const el of root.querySelectorAll('section[data-section]')) io.observe(el)
    return () => io.disconnect()
  }, [])

  return (
    <div className={s.page} data-current={current ?? ''} data-testid="settings-page">
      <div className={s.head}>
        <PageHeader title={t('nav.title')} />
        <p className={s.lead}>{t('page.lead')}</p>
      </div>
      <div className={s.layout}>
        <nav className={s.toc} aria-label={t('toc.label')} data-testid="settings-toc">
          <ul className={s.tocList}>
            {SECTIONS.map((id) => (
              <li key={id}>
                <Link
                  className={s.tocLink}
                  to={{ search: `?section=${id}`, hash: '' }}
                  replace={current !== undefined}
                  aria-current={active === id ? 'true' : undefined}
                  data-testid={`settings-toc-${id}`}
                >
                  <Icon name={SECTION_ICON[id]} size={16} />
                  <span className={s.tocText}>
                    <span>{t(`section.${id}`)}</span>
                    <span className={s.tocHint}>{t(`section.${id}.hint`)}</span>
                  </span>
                  <span className={s.tocChevron} aria-hidden="true">
                    <Icon name="right" size={16} />
                  </span>
                </Link>
              </li>
            ))}
          </ul>
          <p className={s.tocNote} data-testid="settings-toc-note">
            {t('toc.note')} <Link to="/system/agents">{t('toc.agents')}</Link>
            {' · '}
            <Link to="/system/llm-log">{t('toc.llmlog')}</Link>
          </p>
        </nav>
        <div className={s.sections} ref={sectionsRef}>
          <Link className={s.back} to={{ search: '' }} data-testid="settings-back">
            <Icon name="chevronLeft" size={16} />
            {t('nav.title')}
          </Link>
          {SECTIONS.map((id) => {
            const Body = BODY[id]
            return (
              <section
                key={id}
                id={id}
                data-section={id}
                data-current={current === id ? '' : undefined}
                className={s.section}
                aria-labelledby={`${id}-title`}
                data-testid={`settings-section-${id}`}
              >
                <h2 id={`${id}-title`} className={s.sectionTitle}>
                  <span className={s.titleIcon}>
                    <Icon name={SECTION_ICON[id]} size={18} />
                  </span>
                  {t(`section.${id}`)}
                </h2>
                <Body t={t} />
              </section>
            )
          })}
        </div>
      </div>
    </div>
  )
}

// /system/settings/<section> (an old link to a section as a path) → ?section=<section>, keeping
// the rest of the query and the hash.
export function SectionPathRedirect() {
  const { section = '' } = useParams()
  const { search, hash } = useLocation()
  const q = new URLSearchParams(search)
  q.set('section', section)
  return <Navigate replace to={{ pathname: '/system/settings', search: `?${q}`, hash }} />
}
