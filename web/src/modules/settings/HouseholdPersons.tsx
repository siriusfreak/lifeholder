import { useMutation, useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type Person, pendingRelationships, relationships, setMe, useMe } from '../../app/me.ts'
import { IdentityService } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import s from './settings.module.css'

// The household's persons and their relationships (ADR 0008 §1), and the one-time confirmation of the
// relationship lifeholder assumed for a household of two that had tax years: the German tax return
// already treats such a household as a married couple (owner decision 10). Either member confirms it,
// or corrects it to a registered partnership or to living together unmarried. Adding children and other
// people without a login comes with household administration.

export const personsMessages = defineMessages({
  en: {
    'persons.title': 'People',
    'persons.hint':
      'Everyone the household’s records are about: the members and people without a login (children). The tax estimate builds on the relationships between them.',
    'persons.child': 'child',
    'persons.adult': 'adult',
    'rel.married': '{a} and {b}: married',
    'rel.registered_partner': '{a} and {b}: registered partners',
    'rel.cohabiting': '{a} and {b}: living together, not married',
    'rel.parent_of': '{a} is a parent of {b}',
    'rel.since': 'since {date}',
    'confirm.title': 'Confirm your marital status',
    'confirm.text':
      'The tax estimate treats {a} and {b} as a married couple (joint assessment), so lifeholder recorded you as married. Is that right?',
    'confirm.married': 'Yes, married',
    'confirm.partner': 'Registered partnership',
    'confirm.cohabiting': 'No, not married',
    'confirm.cohabitingHint':
      'Then the tax estimate no longer assesses you jointly: each of you files alone.',
    'confirm.failed': 'That did not work: {reason}',
    someone: 'someone',
  },
  lazy: import.meta.glob('./HouseholdPersons.[a-z][a-z].ts', { import: 'default' }),
})

type Kind = 'married' | 'registered_partner' | 'cohabiting'

const REL_KEYS = {
  married: 'rel.married',
  registered_partner: 'rel.registered_partner',
  cohabiting: 'rel.cohabiting',
  parent_of: 'rel.parent_of',
} as const

export function HouseholdPersons() {
  const t = useT(personsMessages)
  const { fmt } = useLocale()
  const transport = useTransport()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const me = useMe().data
  const persons = me?.household?.persons ?? []
  const rels = relationships(me)
  const pending = pendingRelationships(me)
  const confirm = useMutation(IdentityService.method.updateHousehold, {
    onSuccess: (res) => setMe(queryClient, transport, res.me),
  })
  const name = (p: Person | undefined) => p?.displayName || t('someone')
  if (persons.length === 0) return null
  return (
    <>
      <div className={s.row} data-testid="settings-household-persons">
        <div className={s.rowLabel}>
          <span className={s.rowName}>{t('persons.title')}</span>
          <span className={s.rowHint}>{t('persons.hint')}</span>
        </div>
        <div className={s.rowControl}>
          <ul className={s.stack}>
            {persons.map((p) => (
              <li key={p.id} data-testid="settings-household-person">
                {p.displayName}
                {!p.userId && ` · ${t(p.kind === 'child' ? 'persons.child' : 'persons.adult')}`}
              </li>
            ))}
            {rels.map(({ rel, person, other }) => (
              <li key={rel.id} className={s.value} data-testid="settings-household-relationship">
                {REL_KEYS[rel.kind as keyof typeof REL_KEYS]
                  ? t(REL_KEYS[rel.kind as keyof typeof REL_KEYS], {
                      a: name(person),
                      b: name(other),
                    })
                  : rel.kind}
                {rel.validFrom && ` · ${t('rel.since', { date: fmt.date(rel.validFrom) })}`}
              </li>
            ))}
          </ul>
        </div>
      </div>
      {pending.map(({ rel, person, other }) => {
        const answer = (kind: Kind) =>
          confirm.mutate({ confirmRelationships: [{ id: rel.id, kind }] })
        return (
          <div key={rel.id} className={s.row} data-testid="settings-household-confirm">
            <div className={s.rowLabel}>
              <span className={s.rowName}>{t('confirm.title')}</span>
              <span className={s.rowHint}>
                {t('confirm.text', { a: name(person), b: name(other) })}
              </span>
              <span className={s.rowHint}>{t('confirm.cohabitingHint')}</span>
              {confirm.error && (
                <span className={s.error} role="alert">
                  {t('confirm.failed', { reason: errorText(confirm.error) })}
                </span>
              )}
            </div>
            <div className={s.rowControl}>
              <div className={s.inline}>
                <Button isDisabled={confirm.isPending} onPress={() => answer('married')}>
                  {t('confirm.married')}
                </Button>
                <Button
                  variant="ghost"
                  isDisabled={confirm.isPending}
                  onPress={() => answer('registered_partner')}
                >
                  {t('confirm.partner')}
                </Button>
                <Button
                  variant="ghost"
                  isDisabled={confirm.isPending}
                  onPress={() => answer('cohabiting')}
                >
                  {t('confirm.cohabiting')}
                </Button>
              </div>
            </div>
          </div>
        )
      })}
    </>
  )
}
