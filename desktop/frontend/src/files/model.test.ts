import { expect, it } from 'vitest'

import type { FileStatus, Lock, StatusResult } from '../api/types'
import { canForce, filterLocks, treeRows } from './model'

const file = (path: string): FileStatus => ({
  path,
  abs_path: path,
  local: 'unchanged',
  remote: 'current',
  tracked: true,
  lockable: true,
  text: false,
  lock: null,
  have_commit: 1,
  head_commit: 1,
  size: 1,
  readonly: true,
  conflict: null,
})

const listings: Record<string, StatusResult> = {
  '': { dirs: [{ path: 'Content', name: 'Content' }], files: [file('b.txt'), file('A.txt')] },
  Content: { dirs: [{ path: 'Content/Maps', name: 'Maps' }], files: [file('Content/c.uasset')] },
}

const shape = (open: string[]) =>
  treeRows((dir) => listings[dir], new Set(open)).map(
    (r) => `${r.depth} ${r.kind} ${r.kind === 'file' ? r.file.path : r.path}`,
  )

it('shows folders before files and only the open folders', () => {
  expect(shape([])).toEqual(['0 dir Content', '0 file A.txt', '0 file b.txt'])
})

it('shows that an opened folder is being read', () => {
  expect(shape(['Content', 'Content/Maps'])).toEqual([
    '0 dir Content',
    '1 dir Content/Maps',
    '2 loading Content/Maps',
    '1 file Content/c.uasset',
    '0 file A.txt',
    '0 file b.txt',
  ])
})

const lock = (path: string, login: string): Lock => ({
  path,
  owner: { id: 1, login, display_name: login },
  workspace_id: 'w',
  workspace_name: 'w',
  host_name: 'PC',
  branch: 'main',
  comment: '',
  created_at: '',
})

it('filters the locks by owner and path', () => {
  const locks = [lock('Content/Roof.uasset', 'me'), lock('Content/Door.uasset', 'ivan')]
  expect(filterLocks(locks, 'mine', '', 'me')).toEqual([locks[0]])
  expect(filterLocks(locks, 'others', '', 'me')).toEqual([locks[1]])
  expect(filterLocks(locks, 'all', 'door', 'me')).toEqual([locks[1]])
})

it('lets only a maintainer or an admin release the lock of another', () => {
  expect([canForce('maintainer'), canForce('admin')]).toEqual([true, true])
  expect([canForce('writer'), canForce(undefined)]).toEqual([false, false])
})
