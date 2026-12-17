// What the tab «Изменения» shows and allows (05 §5), apart from the drawing.
import type { AgentError } from '../api/errors'
import type { FileStatus, LocalState, PendingCommitDetails } from '../api/types'

export const messageLimit = 10_000

export type Grouping = 'list' | 'folders' | 'levels'

export interface StatusMark {
  letter: 'A' | 'M' | 'D' | '!' | '–'
  /** The key of the text of the mark in the translations. */
  key: 'added' | 'modified' | 'deleted' | 'conflicted' | 'excluded'
  color: string
}

const marks: Partial<Record<LocalState, StatusMark>> = {
  added: { letter: 'A', key: 'added', color: 'text-green-600' },
  modified: { letter: 'M', key: 'modified', color: 'text-blue-600' },
  deleted: { letter: 'D', key: 'deleted', color: 'text-red-600' },
  conflicted: { letter: '!', key: 'conflicted', color: 'text-red-600' },
  excluded: { letter: '–', key: 'excluded', color: 'text-zinc-500' },
}

export const statusMark = (local: LocalState): StatusMark | null => marks[local] ?? null

export interface SendState {
  selected: FileStatus[]
  message: string
  /** An operation runs in the working copy. */
  busy: boolean
}

export const canSend = ({ selected, message, busy }: SendState): boolean =>
  !busy &&
  selected.length > 0 &&
  message.trim() !== '' &&
  !selected.some((f) => f.local === 'conflicted')

/** The selected files that have to be received before they can be sent. */
export const outdatedOf = (selected: FileStatus[]): FileStatus[] =>
  selected.filter(
    (f) => (f.local === 'modified' || f.local === 'deleted') && f.remote !== 'current',
  )

export function splitPath(path: string): { folder: string; name: string } {
  const slash = path.lastIndexOf('/')
  return { folder: path.slice(0, slash + 1), name: path.slice(slash + 1) }
}

export function matches(file: FileStatus, search: string): boolean {
  return file.path.toLowerCase().includes(search.trim().toLowerCase())
}

export type Section = 'conflicts' | 'excluded'

export type Row =
  | { kind: 'section'; id: Section; count: number; open: boolean }
  | {
      kind: 'group'
      id: string
      /** The folder name, or the level of the actors. */
      label: string
      level: boolean
      depth: number
      open: boolean
      paths: string[]
    }
  | { kind: 'file'; file: FileStatus; section: Section | 'changes'; depth: number; short: boolean }

export interface RowsInput {
  conflicts: FileStatus[]
  changes: FileStatus[]
  excluded: FileStatus[]
  grouping: Grouping
  search: string
  /** The groups and sections that the user turned from their initial state. */
  toggled: ReadonlySet<string>
}

interface Folder {
  folders: Map<string, Folder>
  files: FileStatus[]
}

const byName = (a: string, b: string) => a.localeCompare(b, undefined, { sensitivity: 'base' })

function fileRow(file: FileStatus, depth: number, short: boolean): Row {
  return { kind: 'file', file, section: 'changes', depth, short }
}

/** The changes as a tree of folders, a folder is open until it is closed. */
function folderRows(files: FileStatus[], toggled: ReadonlySet<string>): Row[] {
  const root: Folder = { folders: new Map(), files: [] }
  for (const file of files) {
    let folder = root
    for (const part of file.path.split('/').slice(0, -1)) {
      let next = folder.folders.get(part)
      if (!next) {
        next = { folders: new Map(), files: [] }
        folder.folders.set(part, next)
      }
      folder = next
    }
    folder.files.push(file)
  }
  const pathsOf = (folder: Folder): string[] => [
    ...[...folder.folders.values()].flatMap(pathsOf),
    ...folder.files.map((f) => f.path),
  ]
  const rows: Row[] = []
  const walk = (folder: Folder, prefix: string, depth: number) => {
    for (const name of [...folder.folders.keys()].sort(byName)) {
      const child = folder.folders.get(name)!
      const id = `folder:${prefix}${name}`
      const open = !toggled.has(id)
      rows.push({
        kind: 'group',
        id,
        label: name,
        level: false,
        depth,
        open,
        paths: pathsOf(child),
      })
      if (open) walk(child, `${prefix}${name}/`, depth + 1)
    }
    for (const file of folder.files) rows.push(fileRow(file, depth, true))
  }
  walk(root, '', 0)
  return rows
}

/** The actors of a level (04 §5.4) as one node, closed until it is opened. */
function levelRows(files: FileStatus[], toggled: ReadonlySet<string>): Row[] {
  const levels = new Map<string, FileStatus[]>()
  const others: FileStatus[] = []
  for (const file of files) {
    if (!file.ofpa) {
      others.push(file)
      continue
    }
    const actors = levels.get(file.ofpa.level)
    if (actors) actors.push(file)
    else levels.set(file.ofpa.level, [file])
  }
  const rows: Row[] = []
  for (const level of [...levels.keys()].sort(byName)) {
    const actors = levels.get(level)!
    const id = `level:${level}`
    const open = toggled.has(id)
    const paths = actors.map((f) => f.path)
    rows.push({ kind: 'group', id, label: level, level: true, depth: 0, open, paths })
    if (open) rows.push(...actors.map((f) => fileRow(f, 1, false)))
  }
  rows.push(...others.map((f) => fileRow(f, 0, false)))
  return rows
}

/** The rows of the one virtualized list: conflicts, changes, excluded files. */
export function buildRows(input: RowsInput): Row[] {
  const keep = (list: FileStatus[]) => list.filter((f) => matches(f, input.search))
  const conflicts = keep(input.conflicts)
  const changes = keep(input.changes)
  const excluded = keep(input.excluded)

  const rows: Row[] = []
  if (conflicts.length > 0) {
    const open = !input.toggled.has('conflicts')
    rows.push({ kind: 'section', id: 'conflicts', count: conflicts.length, open })
    if (open) {
      for (const file of conflicts) {
        rows.push({ kind: 'file', file, section: 'conflicts', depth: 0, short: false })
      }
    }
  }
  if (input.grouping === 'folders') rows.push(...folderRows(changes, input.toggled))
  else if (input.grouping === 'levels') rows.push(...levelRows(changes, input.toggled))
  else rows.push(...changes.map((f) => fileRow(f, 0, false)))
  if (excluded.length > 0) {
    const open = input.toggled.has('excluded')
    rows.push({ kind: 'section', id: 'excluded', count: excluded.length, open })
    if (open) {
      for (const file of excluded) {
        rows.push({ kind: 'file', file, section: 'excluded', depth: 0, short: false })
      }
    }
  }
  return rows
}

export interface FailureLine {
  path: string
  /** Who holds the lock of the path. */
  owner?: { name: string; host?: string }
  message?: string
}

/**
 * The paths an error of commit.create names. The checks of the agent give
 * `paths`, the refusals of the server give `locks` or `conflicts` (04 §6.3).
 */
export function failureLines(error: AgentError, files: FileStatus[]): FailureLine[] {
  const { paths, locks, conflicts } = error.details as {
    paths?: string[]
    locks?: { path: string; owner: { display_name: string }; host_name: string }[]
    conflicts?: { path: string }[]
  }
  if (locks) {
    return locks.map((l) => ({
      path: l.path,
      owner: { name: l.owner.display_name, host: l.host_name },
    }))
  }
  if (conflicts) return conflicts.map((c) => ({ path: c.path }))
  const lockOf = new Map(files.map((f) => [f.path, f.lock]))
  return (paths ?? []).map((path) => {
    const lock = error.code === 'LOCKED_BY_OTHER' ? lockOf.get(path) : null
    return lock ? { path, owner: { name: lock.owner_name, host: lock.host_name } } : { path }
  })
}

/**
 * The commit that the server has not confirmed, of PENDING_COMMIT (04 §6.6):
 * its description, empty when the journal could not be read.
 */
export function pendingCommit(error: AgentError): { message: string } | null {
  if (error.code !== 'PENDING_COMMIT') return null
  const { message } = error.details as Partial<PendingCommitDetails>
  return { message: typeof message === 'string' ? message : '' }
}
