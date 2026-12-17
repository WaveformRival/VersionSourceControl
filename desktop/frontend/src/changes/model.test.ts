import { describe, expect, it } from 'vitest'

import { AgentError } from '../api/errors'
import type { FileStatus, LocalState } from '../api/types'
import {
  buildRows,
  canSend,
  failureLines,
  outdatedOf,
  pendingCommit,
  type Row,
  statusMark,
} from './model'

const file = (path: string, over: Partial<FileStatus> = {}): FileStatus => ({
  path,
  abs_path: `D:\\P\\${path}`,
  local: 'modified',
  remote: 'current',
  tracked: true,
  lockable: true,
  text: false,
  lock: null,
  have_commit: 1,
  head_commit: 1,
  size: 10,
  readonly: false,
  conflict: null,
  ...over,
})

const actor = (level: string, name: string) =>
  file(`Content/__ExternalActors__/${level}/0/AB/${name}.uasset`, {
    ofpa: { level: `/Game/${level}` },
  })

const rows = (input: Partial<Parameters<typeof buildRows>[0]>) =>
  buildRows({
    conflicts: [],
    changes: [],
    excluded: [],
    grouping: 'list',
    search: '',
    toggled: new Set(),
    ...input,
  })

const shape = (list: Row[]) =>
  list.map((r) => {
    if (r.kind === 'file') return `${r.depth} ${r.section} ${r.file.path.split('/').pop()}`
    if (r.kind === 'group') return `${r.depth} group ${r.label} (${r.paths.length})`
    return `${r.id} (${r.count})`
  })

describe('statusMark', () => {
  it('gives the letters of 05 §5', () => {
    const marked: [LocalState, string][] = [
      ['added', 'A green'],
      ['modified', 'M blue'],
      ['deleted', 'D red'],
      ['conflicted', '! red'],
    ]
    for (const [local, want] of marked) {
      const mark = statusMark(local)!
      expect(`${mark.letter} ${mark.color.split('-')[1]}`).toBe(want)
    }
    expect(statusMark('unchanged')).toBeNull()
  })
})

describe('canSend', () => {
  const ready = { selected: [file('a')], message: 'text', busy: false }

  it('allows a selection with a message', () => {
    expect(canSend(ready)).toBe(true)
  })

  it.each([
    ['nothing is selected', { selected: [] }],
    ['the message is blank', { message: ' \n ' }],
    ['another operation runs', { busy: true }],
    ['a conflict is selected', { selected: [file('a', { local: 'conflicted' })] }],
  ])('refuses when %s', (_, over) => {
    expect(canSend({ ...ready, ...over })).toBe(false)
  })
})

it('counts as outdated only changed and deleted files that are not current', () => {
  const list = [
    file('a', { remote: 'outdated' }),
    file('b', { local: 'deleted', remote: 'deleted_on_server' }),
    file('c'),
    file('d', { local: 'added', remote: 'none', tracked: false }),
  ]
  expect(outdatedOf(list).map((f) => f.path)).toEqual(['a', 'b'])
})

describe('buildRows', () => {
  const changes = [
    actor('Maps/Villa', 'one'),
    actor('Maps/Villa', 'two'),
    actor('Maps/Yard', 'three'),
    file('Content/Maps/Villa.umap'),
  ]

  it('collects the actors of a level into one closed node', () => {
    expect(shape(rows({ changes, grouping: 'levels' }))).toEqual([
      '0 group /Game/Maps/Villa (2)',
      '0 group /Game/Maps/Yard (1)',
      '0 changes Villa.umap',
    ])
  })

  it('opens a level node on demand', () => {
    const toggled = new Set(['level:/Game/Maps/Villa'])
    expect(shape(rows({ changes, grouping: 'levels', toggled }))).toEqual([
      '0 group /Game/Maps/Villa (2)',
      '1 changes one.uasset',
      '1 changes two.uasset',
      '0 group /Game/Maps/Yard (1)',
      '0 changes Villa.umap',
    ])
  })

  it('counts in a level node only what the search finds', () => {
    expect(shape(rows({ changes, grouping: 'levels', search: 'TWO' }))).toEqual([
      '0 group /Game/Maps/Villa (1)',
    ])
  })

  it('draws a tree of folders with the folders first', () => {
    const list = [file('Content/A.uasset'), file('Content/Maps/B.umap'), file('readme.txt')]
    expect(shape(rows({ changes: list, grouping: 'folders' }))).toEqual([
      '0 group Content (2)',
      '1 group Maps (1)',
      '2 changes B.umap',
      '1 changes A.uasset',
      '0 changes readme.txt',
    ])
    const closed = new Set(['folder:Content'])
    expect(shape(rows({ changes: list, grouping: 'folders', toggled: closed }))).toEqual([
      '0 group Content (2)',
      '0 changes readme.txt',
    ])
  })

  it('puts conflicts first and keeps the excluded files closed', () => {
    const input = {
      conflicts: [file('c', { local: 'conflicted' })],
      changes: [file('m')],
      excluded: [file('x', { local: 'excluded' })],
    }
    expect(shape(rows(input))).toEqual([
      'conflicts (1)',
      '0 conflicts c',
      '0 changes m',
      'excluded (1)',
    ])
    expect(shape(rows({ ...input, toggled: new Set(['excluded']) }))).toContain('0 excluded x')
  })

  it('takes 5000 files at once', () => {
    const many = Array.from({ length: 5000 }, (_, i) => actor('Maps/Big', `a${i}`))
    expect(rows({ changes: many })).toHaveLength(5000)
    expect(rows({ changes: many, grouping: 'folders' }).length).toBeGreaterThan(5000)
    expect(rows({ changes: many, grouping: 'levels' })).toHaveLength(1)
  })
})

describe('failureLines', () => {
  const error = (code: string, details: Record<string, unknown>) =>
    new AgentError({ code, message: code, details })

  it('names who holds a lock found by the agent', () => {
    const lock = {
      owner_login: 'ivan',
      owner_name: 'Иван',
      is_mine: false,
      workspace_id: 'w',
      host_name: 'PC-07',
      since: '',
    }
    const lines = failureLines(error('LOCKED_BY_OTHER', { paths: ['a'] }), [file('a', { lock })])
    expect(lines).toEqual([{ path: 'a', owner: { name: 'Иван', host: 'PC-07' } }])
  })

  it('reads the refusals of the server', () => {
    const locks = [{ path: 'a', owner: { display_name: 'Иван' }, host_name: 'PC-07' }]
    expect(failureLines(error('LOCKED_BY_OTHER', { locks }), [])).toEqual([
      { path: 'a', owner: { name: 'Иван', host: 'PC-07' } },
    ])
    const conflicts = [{ path: 'b', kind: 'out_of_date' }]
    expect(failureLines(error('OUT_OF_DATE', { conflicts }), [])).toEqual([{ path: 'b' }])
    expect(failureLines(error('SERVER_UNREACHABLE', {}), [])).toEqual([])
  })

  it('lists the files of an unconfirmed commit and keeps its description', () => {
    const pending = error('PENDING_COMMIT', { message: 'Свет', paths: ['a', 'b'], reason: '503' })
    expect(failureLines(pending, [])).toEqual([{ path: 'a' }, { path: 'b' }])
    expect(pendingCommit(pending)).toEqual({ message: 'Свет' })
    // A record of the journal that could not be read still offers to forget it.
    const broken = error('PENDING_COMMIT', { message: '', paths: [], reason: 'broken' })
    expect(failureLines(broken, [])).toEqual([])
    expect(pendingCommit(broken)).toEqual({ message: '' })
    expect(pendingCommit(error('OUT_OF_DATE', { paths: ['a'] }))).toBeNull()
  })
})
