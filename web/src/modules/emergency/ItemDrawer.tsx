import { useMutation } from '@connectrpc/connect-query'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordNav } from '../../ui/kit/RecordDrawer.tsx'
import s from './emergency.module.css'
import { messages } from './i18n.ts'
import { Fields } from './parts.tsx'
import { EmergencyService, type Item, sectionName, useInvalidateEmergency } from './queries.ts'

// One entry of the binder (?item=<id>): its fields as the binder prints them, where the original
// lies and the note for the spouse; «Изменить» and «Убрать из папки» are the owner's. The spouse's
// entry is only to look at.
export function ItemDrawer({
  item,
  partner,
  nav,
  onEdit,
  onClose,
}: {
  item: Item | undefined
  partner: string
  nav: RecordNav
  onEdit: () => void
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateEmergency()
  const { confirm, dialog } = useConfirm()
  const remove = useMutation(EmergencyService.method.deleteEmergencyItem, {
    onSettled: () => void invalidate(),
  })
  const common = {
    open: true,
    onClose,
    kind: t('dr.kind'),
    icon: 'shield' as const,
    nav,
    testId: 'emergency-drawer',
    closeTestId: 'emergency-drawer-close',
  }
  if (!item) return <RecordDrawer {...common} status={<p className={s.muted}>{t('dr.gone')}</p>} />
  const asOf = item.asOf ? new Date(Number(item.asOf.seconds) * 1000) : undefined
  return (
    <RecordDrawer
      {...common}
      title={item.title}
      meta={
        <>
          <Chip tone="outline">{t(`section.${sectionName(item.section)}`)}</Chip>
          {!item.mine ? (
            <Chip>{item.ownerName}</Chip>
          ) : item.visibility === Visibility.HOUSEHOLD ? (
            <Chip>{t('items.shared', { partner })}</Chip>
          ) : (
            <Chip tone="private">{t('items.private')}</Chip>
          )}
          {item.manual && <Chip>{t('items.manual')}</Chip>}
          {item.gone && <Chip tone="warn">{t('items.gone')}</Chip>}
        </>
      }
      byline={!item.manual && asOf ? t('items.asOf', { date: fmt.date(asOf) }) : undefined}
      notice={!item.mine ? <p className={s.muted}>{t('dr.notMine')}</p> : undefined}
      status={
        <div className={s.tab}>
          <section className={s.sec}>
            <h3 className={s.secTitle}>{t('dr.fields')}</h3>
            <Fields t={t} fields={item.fields.filter((f) => f.key !== 'shared')} />
          </section>
          <dl className={s.kv}>
            <div>
              <dt>{t('items.location')}</dt>
              <dd data-testid="emergency-item-location">{item.location || '—'}</dd>
            </div>
            <div>
              <dt>{t('items.note')}</dt>
              <dd className={s.pre}>{item.note || '—'}</dd>
            </div>
          </dl>
          {remove.isError && (
            <p className={s.error} role="alert">
              {t('failed', { reason: errorText(remove.error) })}
            </p>
          )}
        </div>
      }
      {...(item.mine
        ? {
            footer: (
              <div className={s.footRow}>
                <Button
                  variant="ghost"
                  isDisabled={remove.isPending}
                  onPress={() =>
                    void confirm({
                      title: `${t('items.remove')}: ${item.title}?`,
                      tone: 'danger',
                      confirmLabel: t('items.remove'),
                      onConfirm: async () => {
                        await remove.mutateAsync({ id: item.id })
                        onClose()
                      },
                    })
                  }
                  data-testid="emergency-remove"
                >
                  {t('items.remove')}
                </Button>
                <span className={s.grow} />
                <Button variant="pri" onPress={onEdit} data-testid="emergency-edit">
                  {t('items.edit')}
                </Button>
                {dialog}
              </div>
            ),
          }
        : {})}
    />
  )
}
