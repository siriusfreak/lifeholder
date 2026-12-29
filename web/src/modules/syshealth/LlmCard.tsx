import type { Formatters } from '../../i18n/format.ts'
import { pluralCategory } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import type { Locale } from '../../i18n/messages.ts'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import type { T } from './parts.ts'
import type { LlmSpend } from './queries.ts'
import s from './syshealth.module.css'

export const usd = (fmt: Formatters, v: number) => fmt.money(v.toFixed(2), 'USD')

// The plural form of a count: «1 вызов», «2 вызова», «571 вызов», «5 вызовов».
function pluralForm(locale: Locale, n: number): 'one' | 'few' | 'many' {
  const rule = pluralCategory(locale, n)
  return rule === 'one' ? 'one' : rule === 'few' ? 'few' : 'many'
}

const BAR_W = 10
const GAP = 4
const H = 48

// The LLM spend against the daily budget with the last days as bars (an SVG: heights are
// attributes, not inline styles), the calls and errors of the last 24 hours, and the way to the
// caller's own call log.
export function LlmCard({ t, l }: { t: T; l: LlmSpend }) {
  const { fmt, locale } = useLocale()
  const max = Math.max(l.limitUsd, ...l.days.map((d) => d.usd), 0.01)
  const rate = l.calls24h > 0 ? `${fmt.number((100 * l.errors24h) / l.calls24h, 1)} %` : '—'
  const width = l.days.length * (BAR_W + GAP) - GAP
  return (
    <div data-testid="syshealth-llm">
      <Card
        title={t('llm.title')}
        actions={
          <ButtonLink size="sm" variant="ghost" href="/system/llm-log">
            {t('llm.log')}
          </ButtonLink>
        }
      >
        <div className={s.llm}>
          {!l.configured ? (
            <p className={s.muted}>{t('llm.off')}</p>
          ) : (
            <>
              <div className={s.llmKpi}>
                <span className={s.muted}>{t('llm.today')}</span>
                <span className={s.llmToday} data-testid="syshealth-llm-today">
                  {usd(fmt, l.spentTodayUsd)}
                </span>
                <span className={s.muted}>
                  {l.limitUsd > 0
                    ? t('llm.limit', { limit: usd(fmt, l.limitUsd) })
                    : t('llm.noLimit')}
                </span>
              </div>
              {l.days.length > 0 && (
                <svg
                  className={s.days}
                  viewBox={`0 0 ${width} ${H}`}
                  preserveAspectRatio="none"
                  role="img"
                  aria-label={t('llm.days')}
                >
                  {l.days.map((d, i) => {
                    const h = Math.max(1, Math.round((H * d.usd) / max))
                    return (
                      <g key={d.day}>
                        <title>{`${fmt.date(d.day)}: ${usd(fmt, d.usd)}`}</title>
                        <rect
                          className={s.dayTrack}
                          x={i * (BAR_W + GAP)}
                          y={0}
                          width={BAR_W}
                          height={H}
                          rx={2}
                        />
                        <rect
                          className={s.dayBar}
                          x={i * (BAR_W + GAP)}
                          y={H - h}
                          width={BAR_W}
                          height={h}
                          rx={2}
                        />
                      </g>
                    )
                  })}
                </svg>
              )}
            </>
          )}
          <p className={s.muted} data-testid="syshealth-llm-calls">
            {t(`llm.calls.${pluralForm(locale, l.calls24h)}`, {
              calls: l.calls24h,
              errors: l.errors24h,
            })}{' '}
            · {t('llm.rate', { pct: rate })}
          </p>
        </div>
      </Card>
    </div>
  )
}
