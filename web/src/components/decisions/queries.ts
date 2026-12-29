import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  ActionsService,
  Approval,
  Consent,
  type Decision,
  DecisionStatus,
  GroupBy,
  Origin,
  RiskClass,
  Surface,
  Whose,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { HomeService } from '../../gen/lifeholder/home/v1/home_pb.ts'
import type { RiskClass as KitRisk } from '../../ui/kit/Chip.tsx'

// The decision queue on lifeholder.actions.v1.ActionsService (AGENT-FIRST §2, §5а): what the cards
// of Home, the assistant and the journal read and do. Every mutation refreshes the queue, the
// counters and Home's brief and feed (the actions.* events do the same for other tabs).

export type {
  Decision,
  DecisionGroup,
  DiffRow,
  RevertReport,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
export {
  ActionsService,
  Approval,
  Consent,
  DecisionStatus,
  GroupBy,
  HomeService,
  Origin,
  RiskClass,
  Surface,
  Whose,
}

export const decisionKeys = { all: svcKey(ActionsService) }
export const homeKeys = { all: svcKey(HomeService) }

// The server's class as the kit's code.
export function riskCode(r: RiskClass): KitRisk | undefined {
  switch (r) {
    case RiskClass.R:
      return 'R'
    case RiskClass.P:
      return 'P'
    case RiskClass.C1:
      return 'C1'
    case RiskClass.C2:
      return 'C2'
    case RiskClass.C3:
      return 'C3'
    case RiskClass.X:
      return 'X'
  }
  return undefined
}

export function isOpen(d: Decision): boolean {
  return d.status === DecisionStatus.PROPOSED
}

// A batch approval takes it (C1/C2 of the caller's own, nothing the server excludes).
export function isBatchable(d: Decision): boolean {
  return isOpen(d) && d.batchBlock === '' && d.can?.approve === true
}

// Origins of the journal's actor filter (owner decision fe-history_ui).
export type Actor = 'agent' | 'rule' | 'human'
export const ACTOR_ORIGINS: Readonly<Record<Actor, readonly Origin[]>> = {
  agent: [Origin.CHAT, Origin.AGENT, Origin.MCP, Origin.SCHEDULE],
  rule: [Origin.RULE],
  human: [Origin.USER],
}

export function actorOf(d: Pick<Decision, 'origin'>): Actor {
  if (d.origin === Origin.RULE) return 'rule'
  if (d.origin === Origin.USER) return 'human'
  return 'agent'
}

// Whole days until the plan expires (0 = today), undefined without an expiry.
export function daysLeft(d: Pick<Decision, 'expiresAt'>, now = new Date()): number | undefined {
  if (!d.expiresAt) return undefined
  const ms = timestampDate(d.expiresAt).getTime() - now.getTime()
  return Math.max(0, Math.floor(ms / 86_400_000))
}

export function useInvalidateDecisions(): () => Promise<unknown> {
  const queryClient = useQueryClient()
  return useCallback(
    () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: decisionKeys.all }),
        queryClient.invalidateQueries({ queryKey: homeKeys.all }),
      ]),
    [queryClient],
  )
}

// The queue's mutations, each refreshing the queue and Home after it settles.
export function useDecisionActions() {
  const invalidate = useInvalidateDecisions()
  const opts = { onSettled: invalidate }
  return {
    approve: useMutation(ActionsService.method.approveDecision, opts),
    reject: useMutation(ActionsService.method.rejectDecision, opts),
    edit: useMutation(ActionsService.method.editDecision, opts),
    batch: useMutation(ActionsService.method.batchApproveDecisions, opts),
    object: useMutation(ActionsService.method.objectDecision, opts),
    secondApprove: useMutation(ActionsService.method.secondApproveDecision, opts),
    veto: useMutation(ActionsService.method.vetoDecision, opts),
    revert: useMutation(ActionsService.method.revertDecision, opts),
    revertSession: useMutation(ActionsService.method.revertSession, opts),
  }
}
