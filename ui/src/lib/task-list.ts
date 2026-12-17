import type { TaskPhase } from '@/schemas/task'

export interface TaskListFilters {
  phases?: readonly TaskPhase[]
  search?: string
  active?: boolean
}

export interface TaskCounts {
  total: number
  active: number
  phases: Partial<Record<TaskPhase, number>>
  oldest?: string
  newest?: string
  buckets?: Partial<Record<TaskPhase, number[]>>
}

export interface TaskCountsResponse {
  counts: TaskCounts
}

export const maxTaskPageLimit = 500
export const maxTaskSearchLength = 256
export const maxTaskSearchTerms = 8

export function normalizeTaskSearch(search: string | undefined): string {
  if (!search) return ''
  const terms = search.trim().toLowerCase().split(/\s+/).filter(Boolean)
  return terms.slice(0, maxTaskSearchTerms).join(' ').slice(0, maxTaskSearchLength).trim()
}

function filterParams(namespace: string, filters: TaskListFilters): Record<string, string> {
  const params: Record<string, string> = { namespace }
  if (filters.phases?.length) params.phase = filters.phases.join(',')
  const search = normalizeTaskSearch(filters.search)
  if (search) params.search = search
  if (filters.active !== undefined) params.active = String(filters.active)
  return params
}

export function taskPageParams(namespace: string, filters: TaskListFilters, limit: number): Record<string, string> {
  return {
    ...filterParams(namespace, filters),
    limit: String(Math.max(1, Math.min(limit, maxTaskPageLimit))),
    view: 'summary',
    sort: 'newest',
  }
}

export function taskCountsParams(namespace: string, buckets?: number): Record<string, string> {
  return buckets ? { namespace, view: 'counts', buckets: String(buckets) } : { namespace, view: 'counts' }
}
