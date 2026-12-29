import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts), loaded when Russian is first used.
export default {
  'page.title': 'Обсуждения',
  'page.lead':
    'Вопросы и комментарии к платежам, документам и договорам. Общие записи обсуждаете вдвоём, личные заметки видите только вы; если запись снова станет личной, супруг(а) её обсуждение больше не увидит.',
  'page.law':
    'Сделку для соразмерного покрытия повседневных нужд семьи, заключённую одним из супругов, закон обычно относит к обоим: оба получают права и обязанности, если из обстоятельств не следует иное, и кроме случая раздельного проживания (§1357 Abs. 1, 3 BGB). Это справка, не юридическая оценка, — но «что это за списание?» лучше выяснить вместе.',
  'filter.label': 'Показать',
  'filter.all': 'Все',
  'filter.forMe': 'Для меня',
  'filter.unread': 'Непрочитанные',
  'filter.mine': 'Мои вопросы',
  loading: 'Загрузка…',
  error: 'Не загрузилось: {reason}',
  empty: 'Обсуждений пока нет. Откройте платёж, документ или договор и напишите комментарий.',
  emptyFilter: 'Здесь пусто.',
  you: 'Вы',
  partner: 'Супруг(а)',
  unread: 'новых: {n}',
  count: 'комментариев: {n}',
  mentioned: 'вас упомянули',
  'forMe.question': '{asker} спрашивает вас',
  'forMe.review': '{asker} просит проверить',
  'byMe.question': 'ждёт ответа: {assignee}',
  'byMe.review': 'на проверке: {assignee}',
  resolved: 'разобрались',
  private: 'личное',
  'kind.transaction': 'Платёж',
  'kind.document': 'Документ',
  'kind.subscription': 'Договор',
  open: 'Открыть',
} satisfies LocaleMessages<typeof messages>
