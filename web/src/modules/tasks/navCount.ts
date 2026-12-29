import { useQuery } from '@connectrpc/connect-query'
import { addDays, TaskService } from './queries.ts'

// The deadlines' horizon of «Дела и сроки»; the tab's counter shares its query.
export const HORIZON_DAYS = 120

// The tab's counter: tasks overdue or due within 7 days that are not snoozed.
export function useDueSoonCount(): number | undefined {
  const q = useQuery(TaskService.method.listDeadlines, { horizonDays: HORIZON_DAYS })
  if (!q.data) return undefined
  const today = q.data.today
  const week = addDays(today, 7)
  return q.data.items.filter(
    (d) =>
      d.task && d.due && d.due <= week && !(d.task.snoozedUntil && d.task.snoozedUntil > today),
  ).length
}
