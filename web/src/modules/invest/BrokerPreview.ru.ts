import type { LocaleMessages } from '../../i18n/messages.ts'
import type { previewMessages } from './BrokerPreview.tsx'

// Russian of previewMessages (BrokerPreview.tsx), loaded when Russian is first used.
export default {
  'bp.toggle': 'Сначала показать, что будет добавлено',
  'bp.loading': 'Читаем «{file}»…',
  'bp.title': 'Предпросмотр «{file}» → {account}',
  'bp.counts': 'Новых: {new} · уже есть: {dup} · не события: {skipped}',
  'bp.possible':
    'Возможно, уже есть из PDF: {n} — снимите галочку, если это та же сделка, иначе она будет учтена дважды.',
  'bp.include': 'Импортировать событие {n}',
  'bp.status.new': 'новое',
  'bp.status.duplicate': 'уже есть',
  'bp.status.skipped': 'пропускается',
  'bp.fromPdf': 'похоже на событие из PDF',
  'bp.commit': 'Импортировать {n}',
  'bp.cancel': 'Отмена',
} satisfies LocaleMessages<typeof previewMessages>
