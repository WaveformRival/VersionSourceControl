// The calls of the tabs «Изменения» and «Входящие». They are not tied to a
// component: a commit goes on while another tab is shown.
import { toast } from 'sonner'

import { call } from '../api/agent'
import { AgentError, errorText, toAgentError } from '../api/errors'
import type { CommitResult, DiscardPendingResult, FileStatus, SyncResult } from '../api/types'
import i18n from '../i18n'
import { useRouter } from '../router'
import { type Failure, useChangesStore } from '../store/changes'
import { syncProblem } from '../sync/model'
import { failureLines, pendingCommit } from './model'

const t = i18n.t.bind(i18n)

const update = (id: string, change: Parameters<ReturnType<typeof store>['update']>[1]) =>
  store().update(id, change)
const store = () => useChangesStore.getState()

export function reportError(error: unknown) {
  toast.error(errorText(t, toAgentError(error)))
}

/** An error that names files is shown with their list, others as a toast. */
export function showFailure(id: string, error: unknown, files: FileStatus[], retry?: () => void) {
  const failed = toAgentError(error)
  const lines = failureLines(failed, files)
  const pending = pendingCommit(failed)
  if (lines.length === 0 && !pending) reportError(failed)
  else {
    const failure: Failure = {
      code: failed.code,
      text: errorText(t, failed),
      lines,
      retry: failed.code === 'OUT_OF_DATE' && retry ? retry : undefined,
    }
    if (pending) {
      // The files of a commit whose journal could not be read are not known.
      const what = pending.message ? t('changes.pendingMessage', { message: pending.message }) : ''
      failure.note = [what, t('changes.forgetHint')].filter(Boolean).join(' ')
      failure.forget = () => void forgetPending(id)
    }
    update(id, () => ({ failure }))
  }
}

/**
 * Receives the latest versions of the paths, of the whole working copy without
 * them; false when some were not received.
 */
async function receive(id: string, paths?: string[]): Promise<boolean> {
  const result = await call<SyncResult>('sync.run', {
    workspace_id: id,
    paths,
    op_id: crypto.randomUUID(),
  })
  toast.success(t('changes.received', { downloaded: result.downloaded, deleted: result.deleted }))
  const problem = syncProblem(result)
  if (problem) {
    const failure = {
      code: problem.code,
      text:
        problem.code === 'FILE_IN_USE'
          ? t('changes.inUse', { count: problem.count })
          : t('changes.notReceived'),
      lines: problem.lines,
    }
    update(id, () => ({ failure }))
  }
  if (result.conflicts.length > 0) {
    // The tab lists them; «Разрешить…» there opens the dialog.
    toast.warning(t('changes.gotConflicts', { count: result.conflicts.length }), {
      duration: 15_000,
      action: {
        label: t('changes.showConflicts'),
        onClick: () => useRouter.getState().go({ page: 'workspace', id, tab: 'changes' }),
      },
    })
  }
  return !problem && result.conflicts.length === 0
}

async function commit(id: string, paths: string[], files: FileStatus[]) {
  const draft = store().drafts[id]
  if (!draft) return
  try {
    const result = await call<CommitResult>('commit.create', {
      workspace_id: id,
      paths,
      message: draft.message.trim(),
      keep_locks: draft.keepLocks ? paths : [],
      op_id: crypto.randomUUID(),
    })
    if (result.commit) {
      toast.success(t('changes.sent', { id: result.commit.id }))
      update(id, () => ({ message: '' }))
    } else {
      toast.success(t('changes.locksReleased', { count: result.released_locks.length }))
    }
    store().select(id, paths, false)
  } catch (error) {
    const outdated = failureLines(toAgentError(error), files).map((l) => l.path)
    showFailure(id, error, files, () => void receiveAndSend(id, outdated, paths, files))
  }
}

/** «Забыть коммит»: the journaled commit is dropped, the files stay (04 §6.6). */
function forgetPending(id: string) {
  return exclusive(id, async () => {
    const result = await call<DiscardPendingResult>('commit.discard_pending', { workspace_id: id })
    toast.success(t(result.discarded ? 'changes.forgotten' : 'changes.nothingToForget'))
  })
}

/** Runs one operation of the tab at a time. */
export async function exclusive(id: string, run: () => Promise<void>) {
  if (store().drafts[id]?.running) return
  update(id, () => ({ running: true, failure: null }))
  try {
    await run()
  } catch (error) {
    reportError(error)
  } finally {
    update(id, () => ({ running: false }))
  }
}

export const send = (id: string, paths: string[], files: FileStatus[]) =>
  exclusive(id, () => commit(id, paths, files))

export const receiveFiles = (id: string, paths?: string[]) =>
  exclusive(id, async () => {
    if (await receive(id, paths)) update(id, () => ({ incoming: new Set<string>() }))
  })

/** «Получить и повторить» of a commit refused with OUT_OF_DATE. */
export const receiveAndSend = (
  id: string,
  outdated: string[],
  paths: string[],
  files: FileStatus[],
) =>
  exclusive(id, async () => {
    if (await receive(id, outdated)) await commit(id, paths, files)
  })

export async function revert(id: string, paths: string[], deleteAdded: boolean) {
  try {
    const result = await call<{ reverted: string[]; failed: { path: string; message: string }[] }>(
      'changes.revert',
      { workspace_id: id, paths, delete_added: deleteAdded, op_id: crypto.randomUUID() },
    )
    store().select(id, result.reverted, false)
    if (result.failed.length > 0) {
      const failure = { code: 'INTERNAL', text: t('changes.notReverted'), lines: result.failed }
      update(id, () => ({ failure }))
    }
  } catch (error) {
    reportError(error)
  }
}

export async function setExcluded(id: string, paths: string[], excluded: boolean) {
  try {
    await call(excluded ? 'changes.exclude' : 'changes.include', { workspace_id: id, paths })
    if (excluded) store().select(id, paths, false)
  } catch (error) {
    reportError(error)
  }
}

export async function lock(id: string, paths: string[]) {
  try {
    await call('locks.acquire', { workspace_id: id, paths })
  } catch (error) {
    showFailure(id, error, [])
  }
}

/** Returns false when changed files need a confirmation to be unlocked. */
export async function unlock(id: string, paths: string[], allowModified: boolean, force = false) {
  try {
    await call('locks.release', {
      workspace_id: id,
      paths,
      allow_modified: allowModified,
      force_others: force,
    })
  } catch (error) {
    if (error instanceof AgentError && error.code === 'LOCAL_CHANGES_PRESENT') return false
    reportError(error)
  }
  return true
}
