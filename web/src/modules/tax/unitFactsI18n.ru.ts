import type { LocaleMessages } from '../../i18n/messages.ts'
import type { ufMessages } from './unitFactsI18n.ts'

// Russian of ufMessages (unitFactsI18n.ts), loaded when Russian is first used.
export default {
  'uf.title': 'Данные партнёров · {year}',
  'uf.needed':
    'Для {year} года налоговой системе нужны итоги каждого участника ({facts}). Каждый решает сам за себя. Передаются только суммы по вашим личным счетам — без номеров, названий и операций; общие счета учитываются и так.',
  'uf.notNeeded':
    'Налоговой системе {year} года личные данные участников не нужны: что бы вы здесь ни выбрали, ничего не передаётся. Выбор вступит в силу, когда они понадобятся.',
  'uf.shares': 'делится',
  'uf.notShared': 'не делится',
  'uf.me': '{name} (вы)',
  'uf.computed': 'итоги от {date}',
  'uf.share': 'Делиться моими итогами',
  'uf.stop': 'Перестать делиться',
  'uf.stopHint': 'Если перестать, переданные итоги сразу удаляются.',
  'uf.error': 'Не сохранено: {reason}',
} satisfies LocaleMessages<typeof ufMessages>
