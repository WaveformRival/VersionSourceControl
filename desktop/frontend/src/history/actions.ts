// The actions with a file of a commit (05 §7).
import { toast } from 'sonner'

import { SystemService } from '../../bindings/avcs/desktop/services'
import { call } from '../api/agent'
import type { StatusResult } from '../api/types'
import { reportError } from '../changes/actions'
import { splitPath } from '../changes/model'
import i18n from '../i18n'
import { absPath } from './model'

const t = i18n.t.bind(i18n)

export interface Version {
  workspaceId: string
  path: string
  commitId: number
}

async function exportRevision({ workspaceId, path, commitId }: Version, dest?: string) {
  const { written_path } = await call<{ written_path: string }>('files.export_revision', {
    workspace_id: workspaceId,
    path,
    commit_id: commitId,
    dest_path: dest,
    op_id: crypto.randomUUID(),
  })
  return written_path
}

export async function openVersion(version: Version) {
  try {
    await SystemService.OpenFile(await exportRevision(version))
  } catch (error) {
    reportError(error)
  }
}

export async function saveVersion(version: Version) {
  try {
    const dest = await SystemService.PickSaveFile(splitPath(version.path).name)
    if (!dest) return
    await exportRevision(version, dest)
    toast.success(t('history.saved', { path: dest }))
  } catch (error) {
    reportError(error)
  }
}

/** What the file is now, to say what a return to a version would overwrite. */
export async function fileStatus(workspaceId: string, path: string) {
  const result = await call<StatusResult>('status.get', {
    workspace_id: workspaceId,
    paths: [path],
  })
  return result.files.at(0)
}

/**
 * «Вернуть файл к этой версии»: the lock first, then the old content in place,
 * which the user sends by an ordinary commit.
 */
export async function restoreVersion(version: Version, root: string) {
  const { workspaceId, path, commitId } = version
  try {
    const file = await fileStatus(workspaceId, path)
    if (file?.lockable && !file.lock?.is_mine) {
      await call('locks.acquire', { workspace_id: workspaceId, paths: [path] })
    }
    await exportRevision(version, absPath(root, path))
    toast.success(t('history.restored', { id: commitId }))
  } catch (error) {
    reportError(error)
  }
}
