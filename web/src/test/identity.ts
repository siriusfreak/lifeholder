import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { Code, ConnectError, type ServiceImpl } from '@connectrpc/connect'
import {
  IdentityService,
  Locale,
  type Me,
  MeSchema,
  Role,
  type ShellPrefs,
  ShellPrefsSchema,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'

// The signed-in member of the web tests and the default IdentityService of the in-memory RPC
// server (rpcDefaults.ts). A test that needs another profile sets it with setTestMe (the English
// UI: meInEnglish) or implements IdentityService itself; setup.ts resets both after each test.
export const testMe: Me = create(MeSchema, {
  id: '00000000-0000-0000-0000-000000000001',
  email: 'owner@example.test',
  displayName: 'Вера',
  locale: Locale.RU,
  role: Role.OWNER,
  llmFallbackPrivate: false,
  household: {
    id: '00000000-0000-0000-0000-0000000000aa',
    name: 'Наш дом',
    historyStart: '2025-01-01',
    members: [
      {
        id: '00000000-0000-0000-0000-000000000001',
        email: 'owner@example.test',
        displayName: 'Вера',
        role: Role.OWNER,
        isMe: true,
      },
      {
        id: '00000000-0000-0000-0000-000000000002',
        email: 'spouse@example.test',
        displayName: 'Олег',
        role: Role.MEMBER,
        isMe: false,
      },
    ],
  },
})

// The spouse's id in testMe's household.
export const testSpouseId = '00000000-0000-0000-0000-000000000002'

let me: Me = testMe
let prefs: ShellPrefs = create(ShellPrefsSchema, { pinned: [], hidden: [], saved: false })
let prefsFail = false
const saves: { pinned: string[]; hidden: string[] }[] = []

// Replaces fields of the test profile (until the end of the test).
export function setTestMe(patch: Partial<MessageInitShape<typeof MeSchema>>): void {
  me = create(MeSchema, { ...testMe, ...patch } as MessageInitShape<typeof MeSchema>)
}

// The household's «load data since» date of the test profile.
export function setTestHistoryStart(historyStart: string): void {
  if (!me.household) return
  me = create(MeSchema, {
    ...me,
    household: { ...me.household, historyStart },
  } as MessageInitShape<typeof MeSchema>)
}

// The test profile stores English as its UI language.
export function meInEnglish(): void {
  setTestMe({ locale: Locale.EN })
}

// The stored shell preferences GetShellPrefs answers with (saved unless said otherwise).
export function setTestPrefs(p: { pinned?: string[]; hidden?: string[]; saved?: boolean }): void {
  prefs = create(ShellPrefsSchema, { pinned: [], hidden: [], saved: true, ...p })
}

// GetShellPrefs fails (Unavailable) until the end of the test.
export function failPrefsRead(): void {
  prefsFail = true
}

// What SaveShellPrefs received in this test, in order.
export function savedPrefs(): readonly { pinned: string[]; hidden: string[] }[] {
  return saves
}

export function resetTestIdentity(): void {
  me = testMe
  prefs = create(ShellPrefsSchema, { pinned: [], hidden: [], saved: false })
  prefsFail = false
  saves.length = 0
}

export const identityDefaults = {
  getMe: () => ({ me }),
  updateMe: (req) => {
    me = create(MeSchema, {
      ...me,
      ...(req.locale !== undefined ? { locale: req.locale } : {}),
      ...(req.displayName !== undefined ? { displayName: req.displayName } : {}),
      ...(req.llmFallbackPrivate !== undefined
        ? { llmFallbackPrivate: req.llmFallbackPrivate }
        : {}),
    } as MessageInitShape<typeof MeSchema>)
    return { me }
  },
  updateHousehold: (req) => {
    if (me.household && req.historyStart !== undefined) {
      me = create(MeSchema, {
        ...me,
        household: { ...me.household, historyStart: req.historyStart },
      } as MessageInitShape<typeof MeSchema>)
    }
    return { me }
  },
  getShellPrefs: () => {
    if (prefsFail) throw new ConnectError('down', Code.Unavailable)
    return { shellPrefs: prefs }
  },
  saveShellPrefs: (req) => {
    saves.push({ pinned: [...req.pinned], hidden: [...req.hidden] })
    prefs = create(ShellPrefsSchema, { pinned: req.pinned, hidden: req.hidden, saved: true })
    return { shellPrefs: prefs }
  },
} satisfies Partial<ServiceImpl<typeof IdentityService>>

export { IdentityService }
