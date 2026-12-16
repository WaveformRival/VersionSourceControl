// What a result of sync.run says about the files that were not received (05 §6).
import type { SyncResult } from '../api/types'
import type { FailureLine } from '../changes/model'

export interface SyncProblem {
  /** FILE_IN_USE when a file is held by another program, else the first code. */
  code: string
  /** How many files have that code. */
  count: number
  lines: FailureLine[]
}

export function syncProblem({ failed }: SyncResult): SyncProblem | null {
  if (failed.length === 0) return null
  const code = failed.some((f) => f.code === 'FILE_IN_USE') ? 'FILE_IN_USE' : failed[0].code
  return {
    code,
    count: failed.filter((f) => f.code === code).length,
    // The explanation of a busy file is in the title of the list.
    lines: failed.map((f) =>
      f.code === 'FILE_IN_USE' ? { path: f.path } : { path: f.path, message: f.message },
    ),
  }
}
