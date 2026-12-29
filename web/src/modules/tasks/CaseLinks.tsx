import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMutation as useTask } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { enumOf } from '../../api/restShape.ts'
import { links } from '../../app/links.ts'
import { ItemKindSchema } from '../../gen/lifeholder/cases/v1/cases_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import s from './CaseLinks.module.css'
import {
  CasesService,
  type ItemKind,
  type ItemName,
  isClosed,
  statusName,
  useInvalidateCases,
} from './cases.ts'
import { messages } from './i18n.ts'

// CaseLinks is the «Дела» part beside a record (a document's page, a Mahnung, a task): the cases
// holding it, and adding it to an open case or to a new one, which then opens in «Дела и сроки».
export function CaseLinks({ kind, id, title }: { kind: ItemName; id: string; title: string }) {
  const t = useT(messages)
  const navigate = useNavigate()
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const itemKind = (enumOf(ItemKindSchema, kind) ?? 0) as ItemKind
  const holding = useQuery(CasesService.method.casesForSubject, { kind: itemKind, id })
  const all = useQuery(CasesService.method.listCases, {})
  const [target, setTarget] = useState<string | null>(null)
  const add = useMutation(CasesService.method.addCaseItem, {
    onSuccess: () => setTarget(null),
    onSettled: () => void invalidate(),
  })
  const create = useMutation(CasesService.method.createCase)
  const createWith = useTask({
    mutationFn: async () => {
      const c = await create.mutateAsync({
        title: title.slice(0, 200) || '—',
        visibility: Visibility.PRIVATE,
      })
      const caseId = c.case?.id ?? ''
      await add.mutateAsync({ id: caseId, kind: itemKind, subjectId: id })
      return caseId
    },
    onSuccess: (caseId: string) => navigate(links.record('case', caseId)),
    onSettled: () => void invalidate(),
  })
  const inIds = new Set((holding.data?.items ?? []).map((c) => c.id))
  const choices = (all.data?.items ?? []).filter((c) => !isClosed(c) && !inIds.has(c.id))
  const err = add.error ?? createWith.error
  const held = holding.data?.items ?? []
  return (
    <section className={s.box} data-testid="case-links">
      <h3 className={s.title}>{t('links.title')}</h3>
      {held.length > 0 ? (
        <ul className={s.list}>
          {held.map((c) => (
            <li key={c.id}>
              <Link to={links.record('case', c.id)} data-testid="case-link">
                {c.title}
              </Link>{' '}
              <span className={s.muted}>· {t(`status.${statusName(c.status)}`)}</span>
            </li>
          ))}
        </ul>
      ) : (
        <p className={s.muted}>{holding.isPending ? '…' : t('links.none')}</p>
      )}
      <div className={s.add}>
        {choices.length > 0 && (
          <>
            <div className={s.pick}>
              <Select<string>
                aria-label={t('links.choose')}
                placeholder={t('links.choose')}
                value={target}
                onChange={setTarget}
                options={choices.map((c) => ({ id: c.id, label: c.title }))}
                data-testid="case-links-select"
              />
            </div>
            <Button
              isDisabled={!target || add.isPending}
              onPress={() => target && add.mutate({ id: target, kind: itemKind, subjectId: id })}
              data-testid="case-links-add"
            >
              {t('links.add')}
            </Button>
          </>
        )}
        <Button
          variant="ghost"
          isDisabled={createWith.isPending}
          onPress={() => createWith.mutate()}
          data-testid="case-links-new"
        >
          {t('links.new')}
        </Button>
      </div>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </section>
  )
}
