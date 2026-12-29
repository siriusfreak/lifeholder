import type { LocaleMessages } from '../messages.ts'
import type { greetingMessages } from './greeting.ts'

export default {
  hello: 'Привет, {name}',
  bye: 'Пока',
} satisfies LocaleMessages<typeof greetingMessages>
