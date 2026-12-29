import { useQuery } from '@connectrpc/connect-query'
import { type CSSProperties, Fragment, useState } from 'react'
import { MailService } from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ExternalLink } from '../../ui/kit/ExternalLink.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import '../../ui/kit/Untrusted.css'
import s from './mail.module.css'
import { tidyMailText } from './mailText.ts'
import type { T } from './parts.tsx'

// The page of a message's sanitised HTML (internal/mail.HTMLPath).
export function mailHtmlUrl(id: string, images: boolean): string {
  return `/api/mail/emails/${encodeURIComponent(id)}/html${images ? '?images=1' : ''}`
}

// The message's text as it was sent (papers/inbox-mail.html .mail-body). A message with an HTML
// part shows it in a frame that runs nothing: the server keeps only safe markup and serves it
// under a sandbox CSP, and the frame is sandboxed again here (no scripts, no same origin, so the
// page can neither read the app nor be measured from it: the frame scrolls on its own). Its links
// open the app's confirmation page in a new tab (/inbox/link); its images from the web stay out
// until «Показать картинки», since they tell the sender the mail was opened. A message without
// HTML, or the owner's choice, shows the stored text, tidied. The mail is the owner's own: the
// server answers no one else, and the HTML never reaches an LLM.
export function MailBody({ t, id, text }: { t: T; id: string; text: string }) {
  const q = useQuery(MailService.method.getEmailHtml, { id })
  const [images, setImages] = useState(false)
  const [asText, setAsText] = useState(false)
  const html = q.data?.hasHtml === true
  if (q.isPending) return <Skeleton rows={3} />
  if (!html && !text) return null
  const remote = q.data?.remoteImages ?? 0
  return (
    <div className={s.stack}>
      <div className={s.bodyHead}>
        <h3 className={s.sectionT}>{t('md.text')}</h3>
        <span className={s.untrusted}>
          <Icon name="alert" size={13} />
          {t('md.untrusted')}
        </span>
        {html && !asText && remote > 0 && !images && (
          <Button size="sm" onPress={() => setImages(true)} data-testid="mail-images">
            {t('md.images', { n: remote })}
          </Button>
        )}
        {html && text && (
          <Button
            size="sm"
            variant="ghost"
            onPress={() => setAsText(!asText)}
            data-testid="mail-as-text"
          >
            {t(asText ? 'md.asHtml' : 'md.asText')}
          </Button>
        )}
      </div>
      {html && !asText ? (
        <iframe
          className={s.htmlFrame}
          style={
            { '--mail-frame-guess': `${q.data?.height || frameGuess(text)}px` } as CSSProperties
          }
          title={t('md.frame')}
          src={mailHtmlUrl(id, images)}
          sandbox="allow-popups allow-popups-to-escape-sandbox"
          referrerPolicy="no-referrer"
          data-testid="mail-html"
        />
      ) : (
        <MailText text={text} />
      )}
    </div>
  )
}

// frameGuess is how tall the frame of a message's HTML is likely to be from its stored text, when
// the server sends no guess from the HTML itself (GetEmailHtml.height; the frame cannot be
// measured): a receipt gets a short frame, a long newsletter the tallest one (CSS bounds it), so
// a short mail does not sit in a tall empty box.
export function frameGuess(text: string): number {
  let lines = 0
  for (const line of text.split('\n')) lines += Math.max(1, Math.ceil(line.length / 70))
  return lines * 24 + 96
}

// MailText is a plain-text body: paragraphs kept, a «Text<https://…>» or «[Text](https://…)» link
// one chip with its domain that asks before it opens; nothing in it is ever markup.
export function MailText({ text }: { text: string }) {
  return (
    <div className="kit-untrusted" data-testid="mail-body">
      {tidyMailText(text).map((p, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the parts of one fixed text, in order.
        <Fragment key={i}>
          {p.url ? <ExternalLink href={p.url}>{p.text}</ExternalLink> : p.text}
        </Fragment>
      ))}
    </div>
  )
}
