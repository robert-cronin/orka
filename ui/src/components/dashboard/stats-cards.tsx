import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { ListTodo, Play, CheckCircle, XCircle, MessageSquare, Bot, Wrench } from 'lucide-react'
import type { TaskPhase } from '@/schemas/task'
import type { TaskCounts } from '@/lib/task-list'
import { Skeleton } from '@/components/ui/skeleton'
import { Sparkline } from '@/components/ui/sparkline'
import { phaseStyle } from '@/lib/task-status'
import { cn } from '@/lib/utils'
import type { LoadProblem } from '@/lib/load-problem'

interface StatsCardsProps {
  taskCounts?: TaskCounts
  tasksProblem?: LoadProblem
  sessionCount?: number
  sessionsTruncated?: boolean
  sessionsProblem?: LoadProblem
  agentCount?: number
  agentsProblem?: LoadProblem
  toolCount?: number
  toolsProblem?: LoadProblem
  isLoading?: boolean
  loading?: { tasks?: boolean; sessions?: boolean; agents?: boolean; tools?: boolean }
}

function ValueSkeleton() {
  return <Skeleton className="h-8 w-16" />
}

function ProblemStat({ resource, problem }: { resource: string; problem: LoadProblem }) {
  const detail = problem.message ? ` (${problem.message})` : ''
  return (
    <div className="space-y-0.5" role="alert">
      <div className="text-sm font-medium">{problem.forbidden ? 'Not authorized' : 'Could not load'}</div>
      <div className="text-xs text-muted-foreground">
        {problem.forbidden
          ? <>Your token lacks <code>{resource}</code> read permission{detail}.</>
          : <>The <code>{resource}</code> request failed{detail}.</>}
      </div>
    </div>
  )
}

function cumulativeSeries(counts: TaskCounts | undefined, phases?: TaskPhase[]): number[] {
  const buckets = counts?.buckets
  if (!buckets) return []
  const all = Object.values(buckets)
  const selected = phases ? phases.map((phase) => buckets[phase] ?? []) : all
  const length = Math.max(0, ...all.map((series) => series.length))
  let acc = 0
  return Array.from({ length }, (_, i) => (acc += selected.reduce((sum, series) => sum + (series[i] ?? 0), 0)))
}

export function StatsCards({
  taskCounts,
  tasksProblem,
  sessionCount,
  sessionsTruncated,
  sessionsProblem,
  agentCount,
  agentsProblem,
  toolCount,
  toolsProblem,
  isLoading,
  loading = {},
}: StatsCardsProps) {
  if (isLoading) {
    return (
      <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <Card key={i}>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <Skeleton className="h-4 w-24" />
              <Skeleton className="h-4 w-4" />
            </CardHeader>
            <CardContent>
              <Skeleton className="h-8 w-16" />
            </CardContent>
          </Card>
        ))}
      </div>
    )
  }

  const total = taskCounts?.total ?? 0
  const running = taskCounts?.phases.Running ?? 0
  const succeeded = taskCounts?.phases.Succeeded ?? 0
  const failed = taskCounts?.phases.Failed ?? 0

  const finished = succeeded + failed
  const successRate = finished > 0 ? Math.round((succeeded / finished) * 100) : null

  const stats = [
    { label: 'Total Tasks', value: total, icon: ListTodo, color: 'text-foreground', spark: 'text-primary', series: cumulativeSeries(taskCounts) },
    { label: 'Running', value: running, icon: Play, color: phaseStyle('Running').textClass, spark: phaseStyle('Running').textClass, series: cumulativeSeries(taskCounts, ['Running']) },
    {
      label: 'Succeeded',
      value: succeeded,
      icon: CheckCircle,
      color: phaseStyle('Succeeded').textClass,
      spark: phaseStyle('Succeeded').textClass,
      sub: successRate !== null ? `${successRate}% success rate` : undefined,
      series: cumulativeSeries(taskCounts, ['Succeeded']),
    },
    { label: 'Failed', value: failed, icon: XCircle, color: phaseStyle('Failed').textClass, spark: phaseStyle('Failed').textClass, series: cumulativeSeries(taskCounts, ['Failed']) },
  ]

  return (
    <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-4">
      {stats.map(({ label, value, icon: Icon, color, spark, sub, series }) => (
        <Card key={label}>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-sm font-medium">{label}</CardTitle>
            <Icon className={`h-4 w-4 ${color}`} />
          </CardHeader>
          <CardContent>
            {loading.tasks ? (
              <ValueSkeleton />
            ) : tasksProblem ? (
              <ProblemStat resource="tasks" problem={tasksProblem} />
            ) : (
              <div className="flex items-end justify-between gap-2">
                <div>
                  <div className="text-2xl font-bold tabular-nums">{value}</div>
                  {sub && <div className="text-xs text-muted-foreground">{sub}</div>}
                </div>
                {series.length > 1 && (
                  <Sparkline data={series} className={cn('opacity-80', spark)} aria-label={`${label} trend`} />
                )}
              </div>
            )}
          </CardContent>
        </Card>
      ))}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-sm font-medium">{sessionsTruncated ? 'Sessions loaded' : 'Sessions'}</CardTitle>
          <MessageSquare className="h-4 w-4 text-muted-foreground" />
        </CardHeader>
        <CardContent>
          {loading.sessions ? (
            <ValueSkeleton />
          ) : sessionsProblem ? (
            <ProblemStat resource="sessions" problem={sessionsProblem} />
          ) : (
            <div className="text-2xl font-bold tabular-nums">{sessionCount ?? 0}</div>
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-sm font-medium">Agents</CardTitle>
          <Bot className="h-4 w-4 text-muted-foreground" />
        </CardHeader>
        <CardContent>
          {loading.agents ? (
            <ValueSkeleton />
          ) : agentsProblem ? (
            <ProblemStat resource="agents" problem={agentsProblem} />
          ) : (
            <div className="text-2xl font-bold tabular-nums">{agentCount ?? 0}</div>
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-sm font-medium">Tools</CardTitle>
          <Wrench className="h-4 w-4 text-muted-foreground" />
        </CardHeader>
        <CardContent>
          {loading.tools ? (
            <ValueSkeleton />
          ) : toolsProblem ? (
            <ProblemStat resource="tools" problem={toolsProblem} />
          ) : (
            <div className="text-2xl font-bold tabular-nums">{toolCount ?? 0}</div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
