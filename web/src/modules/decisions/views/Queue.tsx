import { useId } from 'react'
import { DecisionCard } from '../../../components/decisions/DecisionCard.tsx'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { HumanRow } from '../parts/HumanRow.tsx'
import { batchable, GROUPS, type Group, type Item, openDecisions } from '../queries.ts'
import s from './Queue.module.css'

export interface QueueProps {
  items: readonly Item[]
  selected: ReadonlySet<string>
  onToggle: (id: string) => void
  onSelectMany: (ids: readonly string[], on: boolean) => void
  onAcceptMany: (ids: readonly string[]) => void
  focusedKey: string | null
  highlighted: ReadonlySet<string>
  // The E key: open this decision's edit dialog.
  edit: { id: string; seq: number } | null
}

// The comfortable queue (shell/shell-home.html): overdue, today, this week; in each the plans as
// cards and people's items as rows. A group selects its C1 and C2 plans in one go and says how
// many it leaves out.
export function Queue(props: QueueProps) {
  return (
    <div className={s.queue}>
      {GROUPS.map((g) => {
        const items = props.items.filter((x) => x.group === g)
        return items.length > 0 ? <GroupSection key={g} {...props} group={g} items={items} /> : null
      })}
    </div>
  )
}

function GroupSection({
  group,
  items,
  selected,
  onToggle,
  onSelectMany,
  onAcceptMany,
  focusedKey,
  highlighted,
  edit,
}: QueueProps & { group: Group }) {
  const t = useT(messages)
  const id = useId()
  const name = t(`group.${group}`)
  const ok = batchable(items).map((d) => d.id)
  const open = openDecisions(items)
  const excluded = open.length - ok.length
  const all = ok.length > 0 && ok.every((x) => selected.has(x))
  const some = ok.some((x) => selected.has(x))
  // Runs of people's rows sit in one list between the cards.
  const blocks: (Item | Item[])[] = []
  for (const it of items) {
    const last = blocks.at(-1)
    if (it.kind === 'decision') blocks.push(it)
    else if (Array.isArray(last)) last.push(it)
    else blocks.push([it])
  }
  return (
    <section className={s.group} aria-labelledby={id} data-group={group}>
      <header className={s.head}>
        {ok.length > 0 && (
          <Checkbox
            aria-label={t('group.selectAll', { name })}
            isSelected={all}
            isIndeterminate={some && !all}
            onChange={(on) => onSelectMany(ok, on)}
          />
        )}
        <h2 id={id} className={s.title} data-tone={group}>
          {name}
          <span className={s.count}>{items.length}</span>
        </h2>
        {ok.length > 0 && (
          <span className={s.hint}>
            {t('group.batchHint')}
            {excluded > 0 && ` · ${t('group.excluded', { n: excluded })}`}
          </span>
        )}
        {ok.length > 1 && (
          <span className={s.end}>
            <Button size="sm" onPress={() => onAcceptMany(ok)}>
              {t('group.acceptAll', { n: ok.length })}
            </Button>
          </span>
        )}
      </header>
      {blocks.map((b) =>
        Array.isArray(b) ? (
          <ul key={b[0]?.key} className={s.rows}>
            {b.map((it) =>
              it.kind === 'decision' ? null : (
                <HumanRow key={it.key} item={it} focused={it.key === focusedKey} />
              ),
            )}
          </ul>
        ) : b.kind === 'decision' ? (
          <DecisionCard
            key={b.key}
            decision={b.decision}
            focused={b.key === focusedKey}
            highlighted={highlighted.has(b.decision.id)}
            {...(edit?.id === b.decision.id ? { editSignal: edit.seq } : {})}
            selection={{
              selected: selected.has(b.decision.id),
              onToggle: () => onToggle(b.decision.id),
            }}
          />
        ) : null,
      )}
    </section>
  )
}
