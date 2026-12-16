import { expect, it } from 'vitest'

import type { Change, Lock } from '../api/types'
import { absPath, filterChanges, firstLine, hasVersion, lockOfOther, relativeTime } from './model'

const change = (path: string, action: Change['action'] = 'modify'): Change => ({
  path,
  action,
  old_blob: null,
  new_blob: null,
  size: 1,
  moved_from: null,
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

it('takes the first line of a message', () => {
  expect(firstLine('Fix roof\r\n\r\ndetails')).toBe('Fix roof')
})

it('has no version of a deleted file', () => {
  expect(hasVersion(change('a'))).toBe(true)
  expect(hasVersion(change('a', 'delete'))).toBe(false)
})

it('finds only the lock of another user, without the case of the path', () => {
  const locks = [lock('Content/A.uasset', 'ivan'), lock('Content/B.uasset', 'me')]
  expect(lockOfOther('content/a.uasset', locks, 'me')?.owner.login).toBe('ivan')
  expect(lockOfOther('Content/B.uasset', locks, 'me')).toBeUndefined()
})

it('builds a path on the disk', () => {
  expect(absPath('D:\\Villa\\', 'Content/A.uasset')).toBe('D:\\Villa\\Content\\A.uasset')
})

it('filters the changes by path', () => {
  const list = [change('Content/Roof.uasset'), change('Content/Door.uasset')]
  expect(filterChanges(list, ' ROOF ')).toEqual([list[0]])
  expect(filterChanges(list, '')).toBe(list)
})

it('tells the time in the language of the user', () => {
  const hourAgo = new Date(Date.now() - 3_600_000).toISOString()
  expect(relativeTime(hourAgo, 'ru')).toContain('назад')
  expect(relativeTime(hourAgo, 'en')).toContain('ago')
})
