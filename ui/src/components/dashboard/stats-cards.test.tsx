import { describe, it, expect } from 'vitest'
import { render, screen } from '@/test/test-utils'
import { StatsCards } from './stats-cards'
import type { TaskCounts } from '@/lib/task-list'

function counts(phases: TaskCounts['phases'], buckets?: TaskCounts['buckets']): TaskCounts {
  const total = Object.values(phases).reduce((sum, count) => sum + count, 0)
  return { total, active: (phases.Running ?? 0) + (phases.Pending ?? 0), phases, ...(buckets ? { buckets } : {}) }
}

describe('StatsCards', () => {
  it('loading state shows skeletons', () => {
    const { container } = render(<StatsCards isLoading />)
    const skeletons = container.querySelectorAll('[class*="animate-pulse"], [data-slot="skeleton"]')
    expect(skeletons.length).toBeGreaterThan(0)
  })

  it('fills in each card as its own list arrives', () => {
    const { container } = render(
      <StatsCards
        taskCounts={counts({ Running: 1 })}
        agentCount={2}
        loading={{ tasks: false, sessions: true, agents: false, tools: true }}
      />,
    )
    expect(screen.getByText('Total Tasks')).toBeInTheDocument()
    expect(screen.getByText('2')).toBeInTheDocument()
    const card = (title: string) => screen.getByText(title).closest('[data-slot="card"]') as HTMLElement
    expect(card('Sessions').querySelector('[data-slot="skeleton"]')).not.toBeNull()
    expect(card('Tools').querySelector('[data-slot="skeleton"]')).not.toBeNull()
    expect(card('Agents').querySelector('[data-slot="skeleton"]')).toBeNull()
    expect(card('Total Tasks').querySelector('[data-slot="skeleton"]')).toBeNull()
    expect(container.querySelectorAll('[data-slot="skeleton"]')).toHaveLength(2)
  })

  it('renders correct counts for each task phase', () => {
    render(<StatsCards taskCounts={counts({ Running: 2, Succeeded: 1, Failed: 1 })} sessionCount={5} agentCount={3} toolCount={7} />)
    expect(screen.getByText('Total Tasks')).toBeInTheDocument()
    expect(screen.getByText('4')).toBeInTheDocument()
    expect(screen.getByText('Running')).toBeInTheDocument()
    expect(screen.getByText('Succeeded')).toBeInTheDocument()
    expect(screen.getByText('Failed')).toBeInTheDocument()
    expect(screen.getByText('5')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
    expect(screen.getByText('7')).toBeInTheDocument()
  })

  it('renders sessions, agents, tools counts', () => {
    render(<StatsCards taskCounts={counts({})} sessionCount={10} agentCount={7} toolCount={4} />)
    expect(screen.getByText('Sessions')).toBeInTheDocument()
    expect(screen.getByText('10')).toBeInTheDocument()
    expect(screen.getByText('Agents')).toBeInTheDocument()
    expect(screen.getByText('7')).toBeInTheDocument()
    expect(screen.getByText('Tools')).toBeInTheDocument()
    expect(screen.getByText('4')).toBeInTheDocument()
  })

  it('shows a not-authorized message on the Sessions card instead of 0', () => {
    render(<StatsCards taskCounts={counts({})} sessionsProblem={{ forbidden: true, message: "not authorized" }} agentCount={1} toolCount={2} />)
    expect(screen.getByText('Not authorized')).toBeInTheDocument()
    expect(screen.getByText(/read permission \(not authorized\)/)).toBeInTheDocument()
    expect(screen.getAllByText('0').length).toBe(4)
  })

  it('zero counts when no data', () => {
    render(<StatsCards />)
    expect(screen.getByText('Total Tasks')).toBeInTheDocument()
    const zeros = screen.getAllByText('0')
    expect(zeros.length).toBe(7)
  })

  it('shows a success-rate indicator derived from finished tasks', () => {
    render(<StatsCards taskCounts={counts({ Succeeded: 3, Failed: 1 })} />)
    expect(screen.getByText('75% success rate')).toBeInTheDocument()
  })

  it('omits the success rate when nothing has finished', () => {
    render(<StatsCards taskCounts={counts({ Running: 1, Pending: 1 })} />)
    expect(screen.queryByText(/success rate/)).not.toBeInTheDocument()
  })

  it('shows server totals beyond any page of tasks', () => {
    render(<StatsCards taskCounts={counts({ Running: 1200, Succeeded: 3600, Failed: 400 })} />)
    const value = (title: string) => (screen.getByText(title).closest('[data-slot="card"]') as HTMLElement).textContent
    expect(value('Total Tasks')).toContain('5200')
    expect(value('Running')).toContain('1200')
    expect(value('Succeeded')).toContain('3600')
    expect(screen.getByText('90% success rate')).toBeInTheDocument()
  })

  it('labels the session count as loaded when more session pages exist', () => {
    render(<StatsCards taskCounts={counts({})} sessionCount={20} sessionsTruncated />)
    expect(screen.getByText('Sessions loaded')).toBeInTheDocument()
    expect(screen.queryByText('Sessions')).not.toBeInTheDocument()
  })

  it('renders trend sparklines when there is more than one task', () => {
    render(<StatsCards taskCounts={counts({ Succeeded: 1, Running: 1 }, { Succeeded: [1, 0, 0], Running: [0, 0, 1] })} />)
    expect(screen.getAllByRole('img', { name: /trend/i })).toHaveLength(4)
    const total = screen.getByRole('img', { name: /total tasks trend/i })
    const ys = (total.querySelector('polyline')?.getAttribute('points') ?? '').trim().split(' ').map((p) => p.split(',')[1])
    expect(ys).toHaveLength(3)
    expect(ys[0]).toBe(ys[1])
    expect(ys[2]).not.toBe(ys[1])
  })

  it('plots a per-status trend, not the aggregate, on each status card', () => {
    render(<StatsCards taskCounts={counts({ Succeeded: 2 }, { Succeeded: [1, 0, 1] })} />)
    const failed = screen.getByRole('img', { name: /failed trend/i })
    const succeeded = screen.getByRole('img', { name: /succeeded trend/i })
    const failedYs = new Set(
      (failed.querySelector('polyline')?.getAttribute('points') ?? '')
        .trim()
        .split(' ')
        .map((p) => p.split(',')[1]),
    )
    expect(failedYs.size).toBe(1)
    const succeededYs = new Set(
      (succeeded.querySelector('polyline')?.getAttribute('points') ?? '')
        .trim()
        .split(' ')
        .map((p) => p.split(',')[1]),
    )
    expect(succeededYs.size).toBeGreaterThan(1)
  })
})
