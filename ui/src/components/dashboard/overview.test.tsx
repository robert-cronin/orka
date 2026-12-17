import { describe, it, expect, beforeEach, vi } from 'vitest'
import { act, render, screen, waitFor, within } from '@/test/test-utils'
import { http, HttpResponse } from 'msw'
import { server } from '@/test/mocks/server'
import { serveTasks, type TaskListRequestLog } from '@/test/mocks/task-list'
import type { Task } from '@/schemas/task'

vi.mock('zustand/middleware', () => ({
  persist: (fn: unknown) => fn,
}))

vi.mock('@tanstack/react-router', async () => {
  const actual = await vi.importActual('@tanstack/react-router')
  return {
    ...actual,
    Link: ({ children, to, ...props }: any) => <a href={to} {...props}>{children}</a>,
    useNavigate: () => vi.fn(),
    useLocation: () => ({ pathname: '/' }),
    Outlet: () => <div data-testid="outlet" />,
  }
})

import { useUIStore } from '@/stores/ui'
import { useAuthStore } from '@/stores/auth'
import { Overview } from './overview'

describe('Overview', () => {
  beforeEach(() => {
    useUIStore.setState({ sidebarCollapsed: false, theme: 'light', namespace: 'default' })
    useAuthStore.setState({ token: 'test-token' })
  })

  it('renders Dashboard heading', () => {
    render(<Overview />)
    expect(screen.getByText('Dashboard')).toBeInTheDocument()
  })

  it('sizes the phase distribution card to its content instead of the recent-tasks column', async () => {
    render(<Overview />)
    const title = await screen.findByText('Phase Distribution')
    expect(title.closest('[data-slot="card"]')).toHaveClass('lg:self-start')
  })

  it('renders without crashing', () => {
    render(<Overview />)
    expect(screen.getByText('Overview of your Orka workspace')).toBeInTheDocument()
  })

  it('passes a 403 on the sessions list through to the Sessions stat card', async () => {
    server.use(
      http.get('/api/v1/sessions', () =>
        HttpResponse.json({ error: { code: 403, message: 'not authorized' } }, { status: 403 }),
      ),
    )
    render(<Overview />)
    await waitFor(() => {
      expect(screen.getByText('Not authorized')).toBeInTheDocument()
    })
    expect(screen.getByText(/read permission \(not authorized\)/)).toBeInTheDocument()
  })

  it('renders Not authorized for tasks, agents, and tools that 403 instead of zero counts', async () => {
    const forbidden = () => HttpResponse.json({ error: { code: 403, message: 'scope missing' } }, { status: 403 })
    server.use(http.get('/api/v1/tasks', forbidden), http.get('/api/v1/agents', forbidden), http.get('/api/v1/tools', forbidden))
    render(<Overview />)
    await waitFor(() => {
      expect(screen.getAllByText('Not authorized').length).toBeGreaterThanOrEqual(6)
    })
    expect(screen.getAllByText(/Not authorized to list tasks \(scope missing\)/)).toHaveLength(2)
    expect(screen.getAllByText(/lacks/).map((el) => el.textContent)).toEqual(
      expect.arrayContaining([expect.stringContaining('agents'), expect.stringContaining('tools'), expect.stringContaining('tasks')]),
    )
  })

  it('says the task list failed instead of showing zero counts and "No tasks yet"', async () => {
    server.use(http.get('/api/v1/tasks', () =>
      HttpResponse.json({ error: { code: 500, message: 'store unavailable' } }, { status: 500 })))
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      render(<Overview />)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000)
      })
    } finally {
      vi.useRealTimers()
    }
    await waitFor(() => {
      expect(screen.getAllByText(/Could not load tasks \(store unavailable\)/)).toHaveLength(2)
    })
    expect(screen.getAllByText('Could not load').length).toBeGreaterThanOrEqual(4)
    expect(screen.queryByText(/No tasks yet/)).not.toBeInTheDocument()
  })

  it('includes Scheduled and Cancelled tasks in the phase distribution', async () => {
    const mk = (name: string, phase: string) => ({
      metadata: { name, namespace: 'default', uid: name, creationTimestamp: new Date().toISOString() },
      spec: { type: 'container' },
      status: { phase },
    })
    server.use(serveTasks([mk('a', 'Running'), mk('b', 'Scheduled'), mk('c', 'Cancelled')] as Task[]))
    render(<Overview />)
    const heading = await screen.findByText('Phase Distribution')
    const card = heading.closest('[data-slot="card"]') as HTMLElement
    expect(card).not.toBeNull()
    await waitFor(() => {
      expect(within(card).getByText('Scheduled')).toBeInTheDocument()
    })
    expect(within(card).getByText('Cancelled')).toBeInTheDocument()
    expect(within(card).getByText('Running')).toBeInTheDocument()
  })

  it('reads task totals and the newest tasks in two requests however many tasks exist', async () => {
    const paged = (resource: string, first: unknown[], second: unknown[]) =>
      http.get(`/api/v1/${resource}`, ({ request }) => {
        const cursor = new URL(request.url).searchParams.get('continue')
        return HttpResponse.json(cursor ? { items: second, metadata: {} } : { items: first, metadata: { continue: `${resource}-next` } })
      })
    const base = Date.parse('2026-01-01T00:00:00Z')
    const tasks = Array.from({ length: 1200 }, (_, i) => ({
      metadata: { name: `task-${String(i).padStart(4, '0')}`, namespace: 'default', uid: `uid-${i}`, creationTimestamp: new Date(base + i * 60_000).toISOString() },
      spec: { type: 'container' },
      status: { phase: i % 4 === 0 ? 'Running' : 'Succeeded' },
    })) as Task[]
    const requests: TaskListRequestLog = []
    server.use(
      serveTasks(tasks, requests),
      paged('sessions', [{ id: 'one' }], [{ id: 'two' }, { id: 'three' }]),
      paged('agents', [{ metadata: { name: 'one' }, spec: {} }], [{ metadata: { name: 'two' }, spec: {} }, { metadata: { name: 'three' }, spec: {} }, { metadata: { name: 'four' }, spec: {} }]),
      paged('tools', [{ metadata: { name: 'one' } }], [{ metadata: { name: 'two' } }, { metadata: { name: 'three' } }, { metadata: { name: 'four' } }, { metadata: { name: 'five' } }]),
    )

    render(<Overview />)
    const cardValue = async (title: string, value: string) => {
      const heading = (await screen.findAllByText(title)).find((element) => element.getAttribute('data-slot') === 'card-title')!
      const card = heading.closest('[data-slot="card"]') as HTMLElement
      await waitFor(() => expect(within(card).getByText(value)).toBeInTheDocument())
      return card
    }
    await cardValue('Total Tasks', '1200')
    await cardValue('Running', '300')
    expect(within(await cardValue('Succeeded', '900')).getByRole('img', { name: /succeeded trend/i })).toBeInTheDocument()
    await cardValue('Sessions', '3')
    await cardValue('Agents', '4')
    await cardValue('Tools', '5')
    expect(await screen.findByText('task-1199')).toBeInTheDocument()
    expect(screen.getByText('task-1190')).toBeInTheDocument()
    expect(screen.queryByText('task-1189')).not.toBeInTheDocument()
    expect(screen.queryByText(/More tasks exist/)).not.toBeInTheDocument()

    expect(requests.map((params) => `${params.get('view')}:${params.get('limit') ?? ''}`).sort()).toEqual(['counts:', 'summary:10'])
    expect(requests.find((params) => params.get('view') === 'counts')?.get('buckets')).toBe('12')
    expect(requests.find((params) => params.get('view') === 'summary')?.get('sort')).toBe('newest')
  })
})
