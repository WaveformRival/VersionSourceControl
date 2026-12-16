import { expect, it } from 'vitest'

import type { SyncResult } from '../api/types'
import { syncProblem } from './model'

const result = (failed: SyncResult['failed']): SyncResult => ({
  downloaded: 1,
  deleted: 0,
  bytes: 1,
  conflicts: [],
  failed,
  head_commit: 2,
  up_to_date: false,
})

it('has no problem when everything was received', () => {
  expect(syncProblem(result([]))).toBeNull()
})

it('counts the files held by another program', () => {
  const failed = [
    { path: 'a', code: 'HASH_MISMATCH', message: 'broken' },
    { path: 'b', code: 'FILE_IN_USE', message: 'busy' },
    { path: 'c', code: 'FILE_IN_USE', message: 'busy' },
  ]
  expect(syncProblem(result(failed))).toEqual({
    code: 'FILE_IN_USE',
    count: 2,
    lines: [{ path: 'a', message: 'broken' }, { path: 'b' }, { path: 'c' }],
  })
})

it('keeps the messages of other failures', () => {
  const failed = [{ path: 'a', code: 'INVALID_PATH', message: 'link' }]
  expect(syncProblem(result(failed))).toEqual({
    code: 'INVALID_PATH',
    count: 1,
    lines: [{ path: 'a', message: 'link' }],
  })
})
