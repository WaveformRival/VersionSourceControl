// What the dialog of conflicts shows and offers for a file (05 §9).
import type { FileStatus } from '../api/types'

/** The conflicts with the file the dialog was opened for in front. */
export function orderConflicts(files: FileStatus[], first: string): FileStatus[] {
  const chosen = files.find((f) => f.path === first)
  return chosen ? [chosen, ...files.filter((f) => f !== chosen)] : files
}

/** There is a file to keep a copy of, unless it is deleted here. */
export const canKeepCopy = (file: FileStatus) => file.conflict?.kind !== 'deleted_vs_modified'

export const deletedOnServer = (file: FileStatus) => file.conflict?.server_blob == null

/** Binary files cannot be merged; the dialog says how to avoid it. */
export const hasBinary = (files: FileStatus[]) => files.some((f) => !f.text)
