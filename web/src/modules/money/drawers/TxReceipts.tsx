import { useQuery } from '@connectrpc/connect-query'
import { Link } from 'react-router'
import { enumName } from '../../../api/restShape.ts'
import { useScope } from '../../../app/scope.tsx'
import {
  ReceiptKindSchema,
  ReceiptSource,
  TxRefRole,
} from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { DocLink } from '../../../ui/viewer/docLink.tsx'
import { messages } from '../i18n.ts'
import { bookingPeriod, moneyHref } from '../links.ts'
import { amountOf, ReceiptService } from '../queries.ts'
import { txMessages } from '../txMessages.ts'
import s from './TxDrawer.module.css'

// The «Чеки» tab: the receipts, invoices and orders from mail and the receipt documents linked to
// this booking that the viewer may see. The email and its PDFs only for the mailbox owner (the
// server leaves them out otherwise); a document opens in the viewer for whoever sees it.
export function TxReceipts({ txId }: { txId: string }) {
  const t = useT(messages)
  const tt = useT(txMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const q = useQuery(ReceiptService.method.listTransactionReceipts, { id: txId })
  const list = q.data?.receipts ?? []
  if (q.isPending) return <p className={s.meta}>{t('drawer.loading')}</p>
  if (list.length === 0)
    return (
      <p className={s.meta} data-testid="tx-no-receipts">
        {tt('drawer.noReceipts')}
      </p>
    )
  return (
    <>
      {list.map((r) => {
        const refund = r.transactions.some((x) => x.id === txId && x.role === TxRefRole.REFUND)
        const isDoc = r.source === ReceiptSource.DOCUMENT
        const doc = isDoc ? r.documents[0] : undefined
        const kind = t(`rc.kind.${enumName(ReceiptKindSchema, r.kind)}` as Parameters<typeof t>[0])
        const total = amountOf({ amount: r.total })
        return (
          <div key={r.id} className={s.card} data-testid="tx-receipt">
            <div className={s.meta}>
              {isDoc ? t('drawer.receiptKindDoc', { kind }) : t('drawer.receiptKind', { kind })} ·{' '}
              {fmt.date(r.date)}
              {refund ? ` · ${t('rc.refund')}` : ''}
              {r.isMine
                ? ''
                : ` · ${t(isDoc ? 'rc.fromDocsOf' : 'rc.fromMailOf', { name: r.ownerName })}`}
            </div>
            <div className={s.row}>
              <strong className={s.grow}>{r.merchant}</strong>
              <span className={s.num}>{fmt.money(total.amount, total.currency)}</span>
            </div>
            {r.items.length > 0 && (
              <>
                <div className={s.meta}>{t('drawer.receiptItems')}</div>
                <ul className={s.items} data-testid="tx-receipt-items">
                  {r.items.map((it, i) => (
                    // biome-ignore lint/suspicious/noArrayIndexKey: receipt lines have no id and may repeat.
                    <li key={i}>
                      {it.qty && it.qty !== 1 ? `${it.qty} × ` : ''}
                      {it.desc}
                      {it.amount ? ` — ${fmt.money(it.amount.amount, it.amount.currency)}` : ''}
                    </li>
                  ))}
                </ul>
              </>
            )}
            <ul className={s.links}>
              {r.isMine && r.emailId && (
                <li>
                  <Link to={`/inbox/all?email=${r.emailId}`} data-testid="tx-receipt-mail">
                    {t('drawer.receiptMail')}
                  </Link>
                </li>
              )}
              {doc && (
                <li>
                  <DocLink id={doc.id} title={doc.filename} testId="tx-receipt-doc">
                    {t('drawer.receiptDoc')}
                  </DocLink>
                </li>
              )}
              {r.isMine &&
                !isDoc &&
                r.documents.map((d) => (
                  <li key={d.id}>
                    <DocLink id={d.id} title={d.filename} testId="tx-receipt-file">
                      {t('drawer.receiptFile', {
                        name: d.filename || t('drawer.receiptFileDefault'),
                      })}
                    </DocLink>
                  </li>
                ))}
              <li>
                <Link to={moneyHref({ tab: 'receipts', period: bookingPeriod(r.date) }, scope)}>
                  {t('drawer.receiptAll')}
                </Link>
              </li>
            </ul>
          </div>
        )
      })}
    </>
  )
}
