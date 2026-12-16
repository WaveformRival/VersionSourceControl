import { QueryClient } from '@tanstack/react-query'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { useOps } from '../store/ops'
import { changedThrottleMs, createEventHandler } from './events'

beforeEach(() => {
  vi.useFakeTimers()
  useOps.getState().clear()
})
afterEach(() => vi.useRealTimers())

function setup() {
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  const notify = vi.fn()
  const handler = createEventHandler({ queryClient, ops: useOps.getState(), notify })
  const invalidated = (key: string) =>
    invalidate.mock.calls.filter(([f]) => f?.queryKey?.[0] === key).length
  return { queryClient, handler, notify, invalidated }
}

test('changes of a working copy are refreshed at most once per period', () => {
  const { handler, invalidated } = setup()
  const change = () => handler.event('workspace_changed', { workspace_id: 'w1' })
  change()
  change()
  change()
  expect(invalidated('changes')).toBe(1)
  vi.advanceTimersByTime(changedThrottleMs)
  expect(invalidated('changes')).toBe(2) // the changes that came during the period
  vi.advanceTimersByTime(changedThrottleMs * 3)
  expect(invalidated('changes')).toBe(2)
  for (const key of ['incoming', 'status', 'locks']) expect(invalidated(key)).toBe(2)
})

test('workspace_info replaces the cached info', () => {
  const { handler, queryClient, invalidated } = setup()
  handler.event('workspace_info', { id: 'w1', name: 'Villa' })
  expect(queryClient.getQueryData(['wsInfo', 'w1'])).toEqual({ id: 'w1', name: 'Villa' })
  expect(invalidated('workspaces')).toBe(1)
})

test('a new commit refreshes the history of the copies of its repository', () => {
  const { handler, queryClient, invalidated } = setup()
  queryClient.setQueryData(['workspaces'], {
    workspaces: [
      { id: 'w1', server_url: 's', repo: 'villa' },
      { id: 'w2', server_url: 's', repo: 'office' },
    ],
  })
  handler.event('server_event', {
    server_url: 's',
    event: { type: 'commit.created', repo: 'villa' },
  })
  expect(invalidated('history')).toBe(1)
})

test('progress is kept until the operation ends', () => {
  const { handler } = setup()
  const progress = { op_id: 'op', stage: 'upload', bytes_done: 0, bytes_total: 100 }
  handler.event('op_progress', progress)
  vi.advanceTimersByTime(2000)
  handler.event('op_progress', { ...progress, bytes_done: 50 })
  expect(useOps.getState().ops.op.speed).toBe(25)
  handler.event('op_finished', { op_id: 'op' })
  expect(useOps.getState().ops).toEqual({})
})

test('the end of an operation asks for the working copies again', () => {
  const { handler, invalidated } = setup()
  handler.event('op_finished', { op_id: 'op' })
  expect(invalidated('workspaces')).toBe(1)
})
