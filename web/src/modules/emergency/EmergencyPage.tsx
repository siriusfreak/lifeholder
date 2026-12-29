import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { PapersHeader } from '../../components/papers/PapersHeader.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { SummaryKind } from '../../gen/lifeholder/share/v1/share_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FilterSearch } from '../../ui/FilterBar.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { Dialog } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { ShareButton } from '../share/action.tsx'
import s from './emergency.module.css'
import { ItemForm } from './forms.tsx'
import { ItemDrawer } from './ItemDrawer.tsx'
import { messages } from './i18n.ts'
import { partnerName, type T, useFieldsLine } from './parts.tsx'
import {
  type BinderLang,
  binderUrl,
  type Candidate,
  EmergencyService,
  type Item,
  type Overview,
  SECTIONS,
  sectionName,
  useInvalidateEmergency,
  type Whose,
} from './queries.ts'

const VIEWS = ['items', 'add'] as const
type View = (typeof VIEWS)[number]
const schema = {
  view: param.oneOf(VIEWS, 'items'),
  item: param.string({ max: 64 }),
  add: param.flag(),
  edit: param.flag(),
  print: param.flag(),
}

// «Бумаги и дела → Notfallordner» (§9.39) on lifeholder.emergency.v1, as the hubs' record tracker:
// the spouse's binders opened by their switch, what needs a hand (the yearly review, an entry gone
// from its register) and the figures on top; the binder's entries by section, each in a drawer
// (?item=<id>); «Добавить из записей» marks entries of the registers, «Вручную» types one. Beside the
// list who sees the binder and when (the absence timer) and the review. «Распечатать» opens the
// printable binder in ru/en/de as before; «Поделиться…» makes it a link.
export function EmergencyPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(EmergencyService.method.getEmergencyOverview, {})
  const review = useMutation(EmergencyService.method.reviewEmergencyBinder)
  const invalidate = useInvalidateEmergency()
  const o = q.data?.overview
  const line = useFieldsLine(t)
  const items = o?.items ?? []
  const groups = useMemo<RecordGroup<Item>[]>(
    () =>
      SECTIONS.map((sec) => ({
        id: String(sec),
        label: t(`section.${sectionName(sec)}`),
        rows: items.filter((it) => it.section === sec),
      })).filter((g) => g.rows.length > 0),
    [items, t],
  )
  const ids = groups.flatMap((g) => g.rows.map((it) => it.id))
  const at = p.item ? ids.indexOf(p.item) : -1
  const nav = {
    onPrev: at > 0 ? () => set({ item: ids[at - 1] ?? '' }) : undefined,
    onNext: at >= 0 && at < ids.length - 1 ? () => set({ item: ids[at + 1] ?? '' }) : undefined,
    ...(at >= 0 ? { index: at, total: ids.length } : {}),
  }
  const openItem = p.item ? items.find((it) => it.id === p.item) : undefined
  const partner = o ? partnerName(t, o) : t('switch.partnerFallback')

  const actions: ActionItem[] = []
  const today = todayLocalIso()
  if (o?.reviewDue && o.reviewDue <= today) {
    actions.push({
      id: 'review',
      chip: { label: t('due.review'), tone: 'warn' },
      text: t('review.due', { date: fmt.date(o.reviewDue) }),
      action: {
        label: t('due.reviewAct'),
        isDisabled: review.isPending,
        onPress: () => review.mutate({}, { onSettled: () => void invalidate() }),
      },
    })
  }
  for (const it of items) {
    if (!it.mine || !it.gone) continue
    actions.push({
      id: `gone-${it.id}`,
      chip: { label: t('due.gone'), tone: 'warn' },
      text: it.title,
      action: { label: t('due.open'), onPress: () => set({ item: it.id }) },
    })
  }

  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : items.length === 0 ? (
    <p className={s.empty}>{t('items.empty')}</p>
  ) : undefined

  return (
    <div className={s.page} data-testid="emergency-page">
      <PapersHeader>
        {/* The binder as a snapshot behind a link (§9.45), e.g. for a trusted person. */}
        <ShareButton summaryKind={SummaryKind.EMERGENCY_BINDER} testId="emergency-share" />
        <Button onPress={() => set({ add: true })} data-testid="emergency-manual">
          <Icon name="plus" size={16} />
          {t('act.manual')}
        </Button>
        <Button variant="pri" onPress={() => set({ print: true })} data-testid="emergency-print">
          {t('act.print')}
        </Button>
      </PapersHeader>
      <p className={s.lead}>{t('page.lead')}</p>
      {o && <Releases t={t} o={o} />}
      <RecordTracker
        testId="emergency-tracker"
        actions={<ActionStrip items={actions} testId="emergency-actions" />}
        kpis={o && <Kpis t={t} o={o} />}
        list={
          <>
            <div className={s.views}>
              <SegmentedControl<View>
                label={t('view.label')}
                value={p.view}
                onChange={(view) => set({ view })}
                options={[
                  { value: 'items', label: t('view.items'), count: items.length },
                  { value: 'add', label: t('view.add') },
                ]}
              />
            </div>
            {p.view === 'items' ? (
              <RecordList<Item>
                label={t('list.label')}
                testId="emergency-items"
                rowTestId="emergency-item"
                rows={items}
                groups={groups}
                rowKey={(it) => it.id}
                rowName={(it) => it.title}
                titleLabel={t('col.what')}
                title={(it) => it.title}
                sub={(it) => line(it.fields)}
                lead={() => <Icon name="shield" size={16} />}
                columns={[
                  {
                    id: 'access',
                    label: t('col.access'),
                    width: 'md',
                    render: (it) =>
                      !it.mine ? (
                        <Chip>{it.ownerName}</Chip>
                      ) : it.visibility === Visibility.HOUSEHOLD ? (
                        <Chip>{t('items.shared', { partner })}</Chip>
                      ) : (
                        <Chip tone="private">{t('items.private')}</Chip>
                      ),
                  },
                  {
                    id: 'location',
                    label: t('col.location'),
                    width: 'lg',
                    priority: 'low',
                    render: (it) => <span className={s.muted}>{it.location || '—'}</span>,
                  },
                ]}
                openId={p.item || null}
                onOpen={(id) => set({ item: id })}
                tone={(it) => (it.gone ? 'attn' : undefined)}
                density={{ value: density, onChange: setDensity }}
                {...(status ? { status } : {})}
                foot={t('list.foot', { n: items.length })}
              />
            ) : (
              <Candidates t={t} onOpen={(id) => set({ view: 'items', item: id })} />
            )}
          </>
        }
        aside={o && <SwitchCard t={t} o={o} />}
      />
      {p.item && o && !p.edit && (
        <ItemDrawer
          item={openItem}
          partner={partner}
          nav={nav}
          onEdit={() => set({ edit: true })}
          onClose={() => set({ item: '' })}
        />
      )}
      <ItemForm
        open={p.add || (p.edit && !!openItem?.mine)}
        item={p.add ? null : (openItem ?? null)}
        onClose={() => set({ add: false, edit: false })}
      />
      <PrintDialog t={t} open={p.print} onClose={() => set({ print: false })} />
    </div>
  )
}

// The spouse's binders their absence timer opened, and how many of their entries the caller sees.
function Releases({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const releases = o.releases.filter((r) => !r.mine)
  if (releases.length === 0) return null
  return (
    <div className={s.releases} data-testid="emergency-partner">
      {releases.map((r) => (
        <p key={r.id} className={s.release} role="status" data-testid="emergency-release">
          <Icon name="alert" size={16} />
          {t('partner.released', {
            name: r.ownerName,
            date: r.releasedAt ? fmt.date(timestampIso(r.releasedAt)) : '—',
            seen: r.lastSeenAt ? fmt.date(timestampIso(r.lastSeenAt)) : '—',
          })}
        </p>
      ))}
    </div>
  )
}

function timestampIso(ts: { seconds: bigint }): Date {
  return new Date(Number(ts.seconds) * 1000)
}

function Kpis({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const mine = o.items.filter((it) => it.mine).length
  const days = o.settings?.deadmanDays
  const items: Kpi[] = [
    {
      id: 'mine',
      label: t('kpi.items'),
      value: <span data-testid="emergency-kpi-mine">{mine}</span>,
    },
    { id: 'partner', label: t('kpi.partner'), value: String(o.items.length - mine) },
    {
      id: 'review',
      label: t('kpi.review'),
      value: o.reviewDue ? fmt.date(o.reviewDue) : t('kpi.reviewNone'),
    },
    {
      id: 'switch',
      label: t('kpi.switch'),
      value: days ? t('switch.days', { n: days }) : t('kpi.switchOff'),
      ...(o.settings?.armed && o.settings.releaseAt
        ? { sub: t('switch.releaseAt', { date: fmt.date(timestampIso(o.settings.releaseAt)) }) }
        : {}),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} columns={4} />
}

// RecipientsConfirm lists whom an armed switch would open the binder to, every other adult, each to
// be ticked; leaving one out is refused with the reason (no hiding from some members yet).
function RecipientsConfirm({
  t,
  o,
  busy,
  onConfirm,
  onCancel,
}: {
  t: T
  o: Overview
  busy: boolean
  onConfirm: () => void
  onCancel: () => void
}) {
  const [ticked, setTicked] = useState<Set<string>>(() => new Set(o.partners.map((p) => p.id)))
  const all = o.partners.every((p) => ticked.has(p.id))
  return (
    <div className={s.stack} data-testid="emergency-recipients">
      <p className={s.line}>{t('switch.confirmHint')}</p>
      {o.partners.map((p) => (
        <Checkbox
          key={p.id}
          isSelected={ticked.has(p.id)}
          onChange={(on) =>
            setTicked((cur) => {
              const next = new Set(cur)
              if (on) next.add(p.id)
              else next.delete(p.id)
              return next
            })
          }
          data-testid={`emergency-recipient-${p.id}`}
        >
          {p.name}
        </Checkbox>
      ))}
      {!all && (
        <p className={s.muted} role="alert" data-testid="emergency-recipients-subset">
          {t('switch.subsetRefused')}
        </p>
      )}
      <div className={s.actions}>
        <Button
          size="sm"
          variant="pri"
          isDisabled={!all || busy}
          onPress={onConfirm}
          data-testid="emergency-recipients-confirm"
        >
          {t('switch.confirm')}
        </Button>
        <Button size="sm" onPress={onCancel}>
          {t('switch.cancel')}
        </Button>
      </div>
    </div>
  )
}

// Who sees the binder and when (§9.39): the absence timer, the yearly review and the refresh from
// the registers. Mail and unmarked records are never opened by it.
function SwitchCard({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateEmergency()
  const done = { onSettled: () => void invalidate() }
  const save = useMutation(EmergencyService.method.saveEmergencySettings, done)
  const review = useMutation(EmergencyService.method.reviewEmergencyBinder, done)
  const refresh = useMutation(EmergencyService.method.refreshEmergencyBinder, done)
  const partner = partnerName(t, o)
  const current = o.settings?.deadmanDays ?? null
  const choices = o.deadmanChoices
  const options = current !== null && !choices.includes(current) ? [...choices, current] : choices
  const mine = o.items.some((i) => i.mine)
  const err = save.error ?? review.error ?? refresh.error
  // The switch opens the binder to every other adult (ADR 0008 §6a); with more than one of them the
  // member confirms the list before it is armed, and a smaller list is refused until hiding from some
  // members exists.
  const [pending, setPending] = useState<number | null>(null)
  const onChange = (v: string | null) => {
    if (!v) return
    if (v === 'off') {
      setPending(null)
      save.mutate({})
    } else if (o.partners.length > 1) {
      setPending(Number(v))
    } else {
      save.mutate({ deadmanDays: Number(v) })
    }
  }
  return (
    <div className={s.aside}>
      <Card title={t('switch.title')} level={2}>
        <div className={s.stack} data-testid="emergency-switch">
          <Select<string>
            label={t('switch.label')}
            value={pending !== null ? String(pending) : current === null ? 'off' : String(current)}
            isDisabled={save.isPending}
            onChange={onChange}
            options={[
              { id: 'off', label: t('switch.off') },
              ...[
                ...options,
                ...(pending !== null && !options.includes(pending) ? [pending] : []),
              ].map((n) => ({
                id: String(n),
                label: t('switch.days', { n }),
              })),
            ]}
            data-testid="emergency-deadman"
          />
          {pending !== null && (
            <RecipientsConfirm
              t={t}
              o={o}
              busy={save.isPending}
              onConfirm={() =>
                save.mutate({ deadmanDays: pending }, { onSuccess: () => setPending(null) })
              }
              onCancel={() => setPending(null)}
            />
          )}
          {o.partners.length === 0 && <p className={s.muted}>{t('switch.noRecipients')}</p>}
          <p className={s.line} data-testid="emergency-switch-state">
            {current === null
              ? t('switch.offState', { partner })
              : t('switch.onState', { days: current, partner })}
          </p>
          <p className={s.muted}>{t('switch.never')}</p>
        </div>
      </Card>
      <Card title={t('review.title')} level={2}>
        {mine ? (
          <div className={s.stack}>
            {o.reviewDue && (
              <p className={s.line} data-testid="emergency-review-due">
                {t('review.due', { date: fmt.date(o.reviewDue) })}
              </p>
            )}
            {o.settings?.reviewedOn && (
              <p className={s.muted}>
                {t('review.last', { date: fmt.date(o.settings.reviewedOn) })}
              </p>
            )}
            <div className={s.actions}>
              <Button
                size="sm"
                isDisabled={review.isPending}
                onPress={() => review.mutate({})}
                data-testid="emergency-review"
              >
                {t('review.done')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                isDisabled={refresh.isPending}
                onPress={() => refresh.mutate({})}
                data-testid="emergency-refresh"
              >
                {t('review.refresh')}
              </Button>
            </div>
            {refresh.data && (
              <p className={s.muted} role="status">
                {t('review.refreshed', { updated: refresh.data.updated, gone: refresh.data.gone })}
              </p>
            )}
          </div>
        ) : (
          <p className={s.muted}>{t('review.none')}</p>
        )}
      </Card>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </div>
  )
}

// «Распечатать»: the printable binder in a language, with what to include; it opens in a new tab
// (print → save as PDF) or downloads as HTML.
function PrintDialog({ t, open, onClose }: { t: T; open: boolean; onClose: () => void }) {
  const { locale } = useLocale()
  const [lang, setLang] = useState<BinderLang>(locale)
  const [whose, setWhose] = useState<Whose>('all')
  return (
    <Dialog
      title={t('print.title')}
      isOpen={open}
      onOpenChange={(v) => !v && onClose()}
      footer={(close) => (
        <>
          <Button variant="ghost" onPress={close}>
            {t('print.close')}
          </Button>
          <ButtonLink href={binderUrl(lang, whose, true)} download data-testid="emergency-download">
            {t('print.download')}
          </ButtonLink>
          <ButtonLink
            variant="pri"
            href={binderUrl(lang, whose, false)}
            target="_blank"
            rel="noopener"
            data-testid="emergency-open"
          >
            {t('print.open')}
          </ButtonLink>
        </>
      )}
    >
      <div className={s.stack} data-testid="emergency-print-dialog">
        <Select<BinderLang>
          label={t('print.lang')}
          value={lang}
          onChange={(v) => v && setLang(v)}
          options={[
            { id: 'ru', label: 'Русский' },
            { id: 'en', label: 'English' },
            { id: 'de', label: 'Deutsch' },
          ]}
          data-testid="emergency-lang"
        />
        <Select<Whose>
          label={t('print.whose')}
          value={whose}
          onChange={(v) => v && setWhose(v)}
          options={[
            { id: 'all', label: t('whose.all') },
            { id: 'mine', label: t('whose.mine') },
            { id: 'partner', label: t('whose.partner') },
          ]}
          data-testid="emergency-whose"
        />
        <p className={s.muted}>{t('print.hint')}</p>
      </div>
    </Dialog>
  )
}

// Candidates shown at once: the registers hold hundreds of rows (every scanned document).
const CANDIDATE_PAGE = 30

// «Добавить из записей»: the caller's records and the shared ones of the registers (accounts,
// contracts, insurance, documents …), by section, each marked into the binder with one press. The
// spouse's private records never come here.
function Candidates({ t, onOpen }: { t: T; onOpen: (itemId: string) => void }) {
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateEmergency()
  const line = useFieldsLine(t)
  const q = useQuery(EmergencyService.method.listEmergencyCandidates, {})
  const mark = useMutation(EmergencyService.method.addEmergencyItem, {
    onSettled: () => void invalidate(),
  })
  const [search, setSearch] = useState('')
  const [limit, setLimit] = useState(CANDIDATE_PAGE)
  const all = q.data?.items ?? []
  const term = search.toLocaleLowerCase()
  const matching = all.filter(
    (c) => !term || `${c.title} ${line(c.fields)}`.toLocaleLowerCase().includes(term),
  )
  const shown = matching.slice(0, limit)
  const groups: RecordGroup<Candidate>[] = SECTIONS.map((sec) => ({
    id: String(sec),
    label: t(`section.${sectionName(sec)}`),
    rows: shown.filter((c) => c.section === sec),
  })).filter((g) => g.rows.length > 0)
  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : shown.length === 0 ? (
    <p className={s.empty}>{t('add.none')}</p>
  ) : undefined
  return (
    <>
      <p className={s.muted}>{t('add.lead')}</p>
      <RecordList<Candidate>
        label={t('cand.label')}
        testId="emergency-candidates"
        rowTestId="emergency-candidate"
        rows={shown}
        groups={groups}
        rowKey={(c) => c.sourceKey}
        rowName={(c) => c.title}
        titleLabel={t('col.what')}
        title={(c) => c.title}
        sub={(c) => line(c.fields)}
        columns={[
          {
            id: 'state',
            label: t('col.access'),
            width: 'sm',
            render: (c) =>
              c.itemId ? (
                <Chip tone="ok">{t('add.marked')}</Chip>
              ) : c.shared ? (
                <Chip>{t('add.shared')}</Chip>
              ) : (
                <span className={s.muted}>—</span>
              ),
          },
        ]}
        // A marked one opens its entry in the binder.
        onOpen={(key) => {
          const id = all.find((c) => c.sourceKey === key)?.itemId
          if (id) onOpen(id)
        }}
        decisions={(c) =>
          c.itemId
            ? undefined
            : [
                {
                  label: t('add.mark'),
                  primary: true,
                  isDisabled: mark.isPending && mark.variables?.sourceKey === c.sourceKey,
                  testId: 'emergency-mark',
                  onPress: () => mark.mutate({ sourceKey: c.sourceKey }),
                },
              ]
        }
        toolbar={
          <FilterSearch
            value={search}
            onChange={(v) => {
              setSearch(v)
              setLimit(CANDIDATE_PAGE)
            }}
            placeholder={t('cand.search')}
            testId="emergency-candidate-search"
          />
        }
        {...(status ? { status } : {})}
        foot={
          matching.length > shown.length ? (
            <span className={s.more}>
              {t('add.count', { shown: shown.length, total: matching.length })}
              <Button
                size="sm"
                variant="ghost"
                onPress={() => setLimit(limit + CANDIDATE_PAGE)}
                data-testid="emergency-candidates-more"
              >
                {t('add.more', { n: Math.min(CANDIDATE_PAGE, matching.length - shown.length) })}
              </Button>
            </span>
          ) : (
            t('add.count', { shown: shown.length, total: matching.length })
          )
        }
      />
      {mark.isError && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(mark.error) })}
        </p>
      )}
    </>
  )
}
