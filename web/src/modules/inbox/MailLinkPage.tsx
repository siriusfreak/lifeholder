import { useNavigate, useSearchParams } from 'react-router'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { externalHref } from '../../ui/kit/ExternalLink.tsx'
import { kitMessages } from '../../ui/kit/messages.ts'
import { messages } from './i18n.ts'
import s from './mail.module.css'

// /inbox/link?url=<address>: where a link in a mail's HTML goes (MailBody.tsx), in a tab of its
// own. The mail's frame can run nothing, so the question ExternalLink asks in a dialog is asked
// here: the domain and the whole address, and nothing opens without «Открыть». A non-http(s)
// address opens nothing. The tab itself goes there (the app's Referrer-Policy sends no referrer).
export function MailLinkPage() {
  const t = useT(messages)
  const k = useT(kitMessages)
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const url = externalHref(params.get('url') ?? '')
  const close = () => {
    window.close()
    // A tab the browser does not let a page close goes to the mail instead.
    navigate('/inbox', { replace: true })
  }
  return (
    <Card title={t('link.title')}>
      <div className={s.linkPage} data-testid="mail-link">
        {url ? (
          <>
            <p>{k('kit.ext.message', { domain: url.hostname })}</p>
            <code className={s.linkUrl}>{url.href}</code>
          </>
        ) : (
          <p>{t('link.bad')}</p>
        )}
        <div className={s.actions}>
          {url && (
            <Button
              variant="pri"
              icon={<Icon name="ext" size={16} />}
              onPress={() => window.open(url.href, '_self')}
            >
              {k('kit.ext.open')}
            </Button>
          )}
          <Button variant="ghost" onPress={close}>
            {t('link.close')}
          </Button>
        </div>
      </div>
    </Card>
  )
}
