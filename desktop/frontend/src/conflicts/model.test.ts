import { describe, expect, it } from 'vitest'

import type { ConflictKind, FileStatus } from '../api/types'
import { canKeepCopy, deletedOnServer, hasBinary, orderConflicts } from './model'

const file = (
  path: string,
  kind: ConflictKind,
  extra: { blob?: string | null; text?: boolean } = {},
): FileStatus => ({
  path,
  abs_path: `D:/p/${path}`,
  local: 'conflicted',
  remote: 'outdated',
  tracked: true,
  lockable: false,
  text: extra.text ?? false,
  lock: null,
  have_commit: 1,
  head_commit: 2,
  size: 1,
  readonly: false,
  conflict: {
    kind,
    server_blob: extra.blob === undefined ? 'b' : extra.blob,
    server_commit: 2,
    base_blob: null,
  },
})

describe('the dialog of conflicts', () => {
  const a = file('a', 'both_modified')
  const b = file('b', 'deleted_vs_modified')
  const c = file('c', 'modified_vs_deleted', { blob: null })

  it('puts the chosen file first', () => {
    expect(orderConflicts([a, b, c], 'c')).toEqual([c, a, b])
    expect(orderConflicts([a, b], 'gone')).toEqual([a, b])
  })

  it('offers a copy of a file that is there', () => {
    expect([a, b, c].map(canKeepCopy)).toEqual([true, false, true])
  })

  it('tells a file deleted on the server', () => {
    expect([a, c].map(deletedOnServer)).toEqual([false, true])
  })

  it('explains binary files only', () => {
    expect(hasBinary([file('t', 'both_added', { text: true })])).toBe(false)
    expect(hasBinary([a])).toBe(true)
  })
})
