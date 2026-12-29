import { useAssistant } from '../../../app/assistant.tsx'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { PageHeader } from '../../../ui/PageHeader.tsx'
import { messages } from '../i18n.ts'
import s from './AssistantHeader.module.css'

// The title of the hub «Помощник» over its tabs (Чат · Поручения · Журнал): what it is and
// «Новое поручение», which opens the assistant with an empty draft.
export function AssistantHeader() {
  const t = useT(messages)
  const assistant = useAssistant()
  return (
    <>
      <PageHeader title={t('hub.title')}>
        <Button variant="pri" icon={<Icon name="plus" size={16} />} onPress={() => assistant.ask()}>
          {t('hub.new')}
        </Button>
      </PageHeader>
      <p className={s.sub}>{t('hub.subtitle')}</p>
    </>
  )
}
