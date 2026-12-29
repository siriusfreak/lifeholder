import { defineMessages } from '../messages.ts'

// A dictionary with a lazy Russian file, for testing.test.ts.
export const greetingMessages = defineMessages({
  en: { hello: 'Hello, {name}', bye: 'Bye' },
  lazy: import.meta.glob('./greeting.[a-z][a-z].ts', { import: 'default' }),
})
