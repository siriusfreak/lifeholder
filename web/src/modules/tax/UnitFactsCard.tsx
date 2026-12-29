import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { MutationError, useTaxMutation } from './expenses.tsx'
import { TaxService } from './rpc.ts'
import css from './tax.module.css'
import { ufMessages } from './unitFactsI18n.ts'

// «Данные партнёров» (ADR 0006 §5, TaxService.GetTaxUnitSharing): who of the year's tax unit shares
// the totals of their private accounts with the others, and the caller's own switch. A member's
// private accounts are never read in another member's scope; with the opt-in the member's own job
// writes totals without account ids, and the year's evaluation stops saying the advice is
// incomplete (core:PRIV01). Shown only for a stored unit with two or more members with a login; a
// failed or unknown answer (an older server) hides it.
export default function UnitFactsCard({ year }: { year: number }) {
  const t = useT(ufMessages)
  const { fmt } = useLocale()
  const q = useQuery(TaxService.method.getTaxUnitSharing, { year }, { enabled: year > 0 })
  const update = useTaxMutation(TaxService.method.updateTaxUnitSharing)
  // The mutation refreshes every tax query (useTaxMutation), this one included.
  const sh = q.data?.sharing
  if (!sh?.available || sh.members.length < 2) return null
  const me = sh.members.find((m) => m.me)
  const facts = sh.neededFacts.join(', ')
  return (
    <section data-testid="tax-unit-sharing">
      <Card
        title={t('uf.title', { year })}
        footer={
          me && (
            <>
              <Button
                size="sm"
                variant={me.shared ? 'ghost' : 'default'}
                data-testid="tax-unit-sharing-toggle"
                isDisabled={update.isPending}
                onPress={() => update.mutate({ year, shared: !me.shared })}
              >
                {me.shared ? t('uf.stop') : t('uf.share')}
              </Button>
              {me.shared && <p className={css.muted}>{t('uf.stopHint')}</p>}
              <MutationError
                errors={[update.error]}
                text={(reason) => t('uf.error', { reason })}
                testId="tax-unit-sharing-error"
              />
            </>
          )
        }
      >
        <p className={css.muted} data-testid="tax-unit-sharing-intro">
          {sh.neededFacts.length > 0
            ? t('uf.needed', { year, facts })
            : t('uf.notNeeded', { year })}
        </p>
        <dl className={css.kv}>
          {sh.members.map((m) => (
            <div key={m.userId} data-testid={`tax-unit-member-${m.userId}`}>
              <dt>{m.me ? t('uf.me', { name: m.displayName }) : m.displayName}</dt>
              <dd>
                <Chip tone={m.shared ? 'ok' : 'neutral'}>
                  {m.shared ? t('uf.shares') : t('uf.notShared')}
                </Chip>
                {m.computedAt && (
                  <span className={css.stamp}>
                    {t('uf.computed', { date: fmt.date(timestampDate(m.computedAt)) })}
                  </span>
                )}
              </dd>
            </div>
          ))}
        </dl>
      </Card>
    </section>
  )
}
