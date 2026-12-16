// What the tabs «Файлы» and «Блокировки» show and allow (05 §8).
import type { FileStatus, Lock, Role, StatusResult } from '../api/types'

export type TreeRow =
  | { kind: 'dir'; path: string; name: string; depth: number; open: boolean }
  | { kind: 'file'; file: FileStatus; depth: number }
  | { kind: 'loading'; path: string; depth: number }

const byName = (a: string, b: string) => a.localeCompare(b, undefined, { sensitivity: 'base' })

const nameOf = (path: string) => path.slice(path.lastIndexOf('/') + 1)

/**
 * The rows of the lazy tree: the loaded folders from the root (''), a folder
 * before the files. `listing` gives what status.get answered for a folder.
 */
export function treeRows(
  listing: (dir: string) => StatusResult | undefined,
  open: ReadonlySet<string>,
): TreeRow[] {
  const rows: TreeRow[] = []
  const walk = (dir: string, depth: number) => {
    const result = listing(dir)
    if (!result) {
      rows.push({ kind: 'loading', path: dir, depth })
      return
    }
    for (const sub of result.dirs ?? []) {
      const expanded = open.has(sub.path)
      rows.push({ kind: 'dir', path: sub.path, name: sub.name, depth, open: expanded })
      if (expanded) walk(sub.path, depth + 1)
    }
    const files = [...result.files].sort((a, b) => byName(nameOf(a.path), nameOf(b.path)))
    for (const file of files) rows.push({ kind: 'file', file, depth })
  }
  walk('', 0)
  return rows
}

/** «Получить» is offered for a file the server has another version of. */
export const isOutdated = (file: FileStatus): boolean =>
  file.remote === 'outdated' ||
  file.remote === 'new_on_server' ||
  file.remote === 'deleted_on_server'

export type LockFilter = 'all' | 'mine' | 'others'

export function filterLocks(
  locks: Lock[],
  filter: LockFilter,
  search: string,
  login: string,
): Lock[] {
  const needle = search.trim().toLowerCase()
  return locks.filter(
    (l) =>
      (filter === 'all' || (l.owner.login === login) === (filter === 'mine')) &&
      l.path.toLowerCase().includes(needle),
  )
}

export const canForce = (role: Role | undefined): boolean =>
  role === 'maintainer' || role === 'admin'
