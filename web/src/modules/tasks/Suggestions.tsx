import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import { currentUrl } from '../../app/legacy.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import {
  CasesService,
  itemName,
  Kind,
  kindName,
  refName,
  type Suggestion,
  useInvalidateCases,
} from './cases.ts'
import type { T } from './rows.ts'
import s from './tasks.module.css'

// suggestionTitle is a suggested case's name in the reader's language: the issuer (or the topic
// when no issuer is known), the reference and, for a tax number, the year.
export function suggestionTitle(t: T, x: Suggestion): string {
  const head = x.issuer || (x.kind !== Kind.GENERAL ? t(`topic.${kindName(x.kind)}`) : '')
  return [head, x.reference, x.year ? String(x.year) : ''].filter(Boolean).join(' · ')
}

const FIRST = 3

// «Похоже на дело»: documents and records sharing an Aktenzeichen, a claim number, a Kassenzeichen
// or a Steuernummer, offered as a new case or as more of an existing one.
export function Suggestions({ t, onOpen }: { t: T; onOpen: (caseId: string) => void }) {
  const { fmt } = useLocale()
  const id = useId()
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const q = useQuery(CasesService.method.listCaseSuggestions, {})
  const [shared, setShared] = useState(true)
  const [all, setAll] = useState(false)
  const accept = useMutation(CasesService.method.acceptCaseSuggestion, {
    onSuccess: (res) => res.case && onOpen(res.case.id),
    onSettled: () => void invalidate(),
  })
  const dismiss = useMutation(CasesService.method.dismissCaseSuggestion, {
    onSettled: () => void invalidate(),
  })
  const items = q.data?.items ?? []
  if (items.length === 0) return null
  const shown = all ? items : items.slice(0, FIRST)
  const err = accept.error ?? dismiss.error
  return (
    <section className={s.sugg} aria-labelledby={id} data-testid="case-suggestions">
      <header className={s.suggHead}>
        <h2 id={id} className={s.suggTitle}>
          {t('sugg.title')} <span className={s.badge}>{items.length}</span>
        </h2>
        <span className={s.muted}>{t('sugg.hint')}</span>
        <span className={s.grow} />
        <Checkbox isSelected={shared} onChange={setShared}>
          {t('sugg.shared')}
        </Checkbox>
      </header>
      <ul className={s.plain}>
        {shown.map((x) => (
          <li key={x.key} className={s.suggItem} data-testid="case-suggestion">
            <div className={s.grow}>
              <strong data-testid="case-suggestion-title">{suggestionTitle(t, x)}</strong>
              <div className={s.muted}>
                {t(`topic.${kindName(x.kind)}`)} · {t(`ref.${refName(x.refKind)}`)} {x.reference} ·{' '}
                {t('sugg.records', { n: x.records.length })}
              </div>
              <ul className={s.suggRecords}>
                {x.records.map((r) => (
                  <li key={`${r.kind}:${r.id}`}>
                    <span className={s.muted}>{t(`item.${itemName(r.kind)}`)}</span>{' '}
                    {r.url ? <Link to={currentUrl(r.url)}>{r.title}</Link> : r.title}
                    {r.date ? <span className={s.muted}> · {fmt.date(r.date)}</span> : null}
                  </li>
                ))}
              </ul>
            </div>
            <div className={s.actions}>
              <Button
                size="sm"
                variant="pri"
                isDisabled={accept.isPending}
                onPress={() =>
                  accept.mutate({
                    key: x.key,
                    visibility: shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
                    ...(x.caseId ? {} : { title: suggestionTitle(t, x).slice(0, 200) }),
                  })
                }
                data-testid="case-suggestion-accept"
              >
                {x.caseId ? t('sugg.addTo', { title: x.caseTitle ?? '' }) : t('sugg.create')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                isDisabled={dismiss.isPending}
                onPress={() => dismiss.mutate({ key: x.key })}
                data-testid="case-suggestion-dismiss"
              >
                {t('sugg.dismiss')}
              </Button>
            </div>
          </li>
        ))}
      </ul>
      {items.length > FIRST && (
        <Button
          size="sm"
          variant="link"
          aria-expanded={all}
          onPress={() => setAll((v) => !v)}
          data-testid="case-suggestions-more"
        >
          {all ? t('sugg.less') : t('sugg.more', { n: items.length })}
        </Button>
      )}
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </section>
  )
}
