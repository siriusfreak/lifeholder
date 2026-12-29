import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { Mode, Risk, Surface } from '../../gen/lifeholder/agent/v1/options_pb.ts'
import {
  AgentInstructionService,
  AgentScheduleService,
} from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import { AgentCallService, AgentPolicyService } from '../../gen/lifeholder/agent/v1/system_pb.ts'
import { TokenService } from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import type { RiskClass } from '../../ui/kit/Chip.tsx'
import { kindNames, type systemMessages } from './systemI18n.ts'

export {
  AgentCallService,
  AgentInstructionService,
  AgentPolicyService,
  AgentScheduleService,
  Mode,
  Risk,
  Surface,
  TokenService,
}

export type SysKey = MessageKey<typeof systemMessages>
export type ST = TFunction<SysKey>

const RISKS: Readonly<Record<number, RiskClass>> = {
  [Risk.R]: 'R',
  [Risk.P]: 'P',
  [Risk.C1]: 'C1',
  [Risk.C2]: 'C2',
  [Risk.C3]: 'C3',
  [Risk.X]: 'X',
}

// The kit's risk code of a class ('' for none).
export function riskCode(r: Risk): RiskClass | undefined {
  return RISKS[r]
}

export const MODE_KEY: Readonly<Record<number, SysKey>> = {
  [Mode.AGENT_APPLY]: 'mode.agent_apply',
  [Mode.HUMAN_IN_APP]: 'mode.human_in_app',
  [Mode.FORBIDDEN]: 'mode.forbidden',
}

// What an agent may do, as words.
export function modeText(t: ST, m: Mode): string {
  const key = MODE_KEY[m]
  return key ? t(key) : t('mode.default')
}

// The name of an action kind, or its code.
export function useKindName(): (kind: string) => string {
  const tk = useT(kindNames)
  return useCallback(
    (kind: string) => (kind in kindNames.ru ? tk(kind as MessageKey<typeof kindNames>) : kind),
    [tk],
  )
}

// After a policy or token change, everything «Агенты» shows is read again.
export function useInvalidateAgents(): () => Promise<unknown> {
  const queryClient = useQueryClient()
  return useCallback(
    () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: svcKey(AgentPolicyService) }),
        queryClient.invalidateQueries({ queryKey: svcKey(AgentCallService) }),
        queryClient.invalidateQueries({ queryKey: svcKey(TokenService) }),
        queryClient.invalidateQueries({ queryKey: svcKey(AgentScheduleService) }),
        queryClient.invalidateQueries({ queryKey: svcKey(AgentInstructionService) }),
      ]),
    [queryClient],
  )
}
