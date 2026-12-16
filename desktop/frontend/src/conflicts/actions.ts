// The buttons of the dialog of conflicts (05 §9).
import { toast } from 'sonner'

import { SystemService } from '../../bindings/avcs/desktop/services'
import { call } from '../api/agent'
import type { FileStatus } from '../api/types'
import { exclusive } from '../changes/actions'
import i18n from '../i18n'
import { useChangesStore } from '../store/changes'

const t = i18n.t.bind(i18n)

export type Resolution = 'mine' | 'theirs'

async function run(id: string, path: string, resolution: Resolution) {
  const result = await call<{
    resolved: string[]
    failed: { path: string; code: string; message: string }[]
  }>('conflicts.resolve', {
    workspace_id: id,
    paths: [path],
    resolution,
    op_id: crypto.randomUUID(),
  })
  if (result.failed.length > 0) {
    const failure = { code: result.failed[0].code, text: t('resolve.failed'), lines: result.failed }
    useChangesStore.getState().update(id, () => ({ failure }))
  }
}

export const resolve = (id: string, path: string, resolution: Resolution) =>
  exclusive(id, () => run(id, path, resolution))

/** The server's version is taken only after the own one is saved. */
export const keepCopyAndTake = (id: string, file: FileStatus) =>
  exclusive(id, async () => {
    const copy = await SystemService.CopyAside(file.abs_path)
    toast.success(t('resolve.copied', { path: copy }))
    await run(id, file.path, 'theirs')
  })
