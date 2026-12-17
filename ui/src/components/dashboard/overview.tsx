import { Link } from '@tanstack/react-router'
import { useTaskCounts, useTaskPage } from '@/hooks/use-tasks'
import { useSessionListAll } from '@/hooks/use-sessions'
import { useAgentListAll } from '@/hooks/use-agents'
import { useToolListAll } from '@/hooks/use-tools'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { PageHeader } from '@/components/layout/page-header'
import { Distribution } from '@/components/ui/distribution'
import { taskPhaseSchema } from '@/schemas/task'
import { StatsCards } from './stats-cards'
import { RecentTasks } from './recent-tasks'
import { NeedsYouCard } from './needs-you-card'
import { loadProblem, loadProblemText } from '@/lib/load-problem'

const PHASES = taskPhaseSchema.options
const trendBuckets = 12
const recentTaskCount = 10

export function Overview() {
  const { data: taskCounts, isLoading: tasksLoading, error: tasksError } = useTaskCounts({ buckets: trendBuckets, refetchInterval: 60000 })
  const { data: recentData, isLoading: recentLoading, error: recentError } = useTaskPage({ limit: recentTaskCount, refetchInterval: 60000 })
  const { data: sessionsData, isLoading: sessionsLoading, error: sessionsError } = useSessionListAll('100', 60000)
  const { data: agentsData, isLoading: agentsLoading, error: agentsError } = useAgentListAll()
  const { data: toolsData, isLoading: toolsLoading, error: toolsError } = useToolListAll()

  const tasksProblem = loadProblem(tasksError, taskCounts !== undefined)
  const recentProblem = loadProblem(recentError, recentData !== undefined)

  const sessionsTruncated = sessionsData?.truncated ?? Boolean(sessionsData?.metadata?.continue)
  const distribution = PHASES.map((phase) => ({
    phase,
    count: taskCounts?.phases[phase] ?? 0,
  })).filter((seg) => seg.count > 0)

  return (
    <div className="space-y-6">
      <PageHeader title="Dashboard" description="Overview of your Orka workspace" action={<Link to="/usage" className="text-sm text-primary underline">Usage and PR outcomes</Link>} />
      <StatsCards
        taskCounts={taskCounts}
        tasksProblem={tasksProblem}
        sessionCount={sessionsData?.items?.length}
        sessionsTruncated={sessionsTruncated}
        sessionsProblem={loadProblem(sessionsError, sessionsData !== undefined)}
        agentCount={agentsData?.items?.length}
        agentsProblem={loadProblem(agentsError, agentsData !== undefined)}
        toolCount={toolsData?.items?.length}
        toolsProblem={loadProblem(toolsError, toolsData !== undefined)}
        loading={{ tasks: tasksLoading, sessions: sessionsLoading, agents: agentsLoading, tools: toolsLoading }}
      />
      <NeedsYouCard />
      <div className="grid gap-6 lg:grid-cols-3">
        <Card className="lg:col-span-1 lg:self-start">
          <CardHeader>
            <CardTitle className="text-sm font-medium">Phase Distribution</CardTitle>
          </CardHeader>
          <CardContent>
            {tasksProblem ? (
              <p className="text-sm text-muted-foreground" role="alert">
                {loadProblemText('tasks', tasksProblem)}
              </p>
            ) : (
              <Distribution segments={distribution} />
            )}
          </CardContent>
        </Card>
        <div className="lg:col-span-2">
          <RecentTasks
            tasks={recentProblem ? undefined : recentData?.items}
            isLoading={recentLoading}
            problem={recentProblem}
          />
        </div>
      </div>
    </div>
  )
}
