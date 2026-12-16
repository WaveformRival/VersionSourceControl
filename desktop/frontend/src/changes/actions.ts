// The calls of the tab «Изменения». They are not tied to a component: a commit
// goes on while another tab is shown.
import { toast } from 'sonner'

import { call } from '../api/agent'
import { AgentError, errorText, toAgentError } from '../api/errors'
import type { CommitResult, FileStatus, SyncResult } from '../api/types'
import i18n from '../i18n'
import { useChangesStore } from '../store/changes'
import { failureLines } from './model'

const t = i18n.t.bind(i18n)

const update = (id: string, change: Parameters<ReturnType<typeof store>['update']>[1]) =>
  store().update(id, change)
const store = () => useChangesStore.getState()

export function reportError(error: unknown) {
  toast.error(errorText(t, toAgentError(error)))
}

/** An error that names files is shown with their list, others as a toast. */
function showFailure(id: string, error: unknown, files: FileStatus[]) {
  const failed = toAgentError(error)
  const lines = failureLines(failed, files)
  if (lines.length === 0) reportError(failed)
  else {
    const failure = { code: failed.code, text: errorText(t, failed), lines }
    update(id, () => ({ failure }))
  }
}

/** Receives the latest versions of the paths; false when some were not received. */
async function receive(id: string, paths: string[]): Promise<boolean> {
  const result = await call<SyncResult>('sync.run', {
    workspace_id: id,
    paths,
    op_id: crypto.randomUUID(),
  })
  toast.success(t('changes.received', { downloaded: result.downloaded, deleted: result.deleted }))
  if (result.failed.length > 0) {
    const failure = {
      code: result.failed[0].code,
      text: t('changes.notReceived'),
      lines: result.failed.map((f) => ({ path: f.path, message: f.message })),
    }
    update(id, () => ({ failure }))
  }
  if (result.conflicts.length > 0) {
    toast.warning(t('changes.gotConflicts', { count: result.conflicts.length }))
  }
  return result.failed.length === 0 && result.conflicts.length === 0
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
    showFailure(id, error, files)
  }
}

/** Runs one operation of the tab at a time. */
async function exclusive(id: string, run: () => Promise<void>) {
  if (store().drafts[id]?.sending) return
  update(id, () => ({ sending: true, failure: null }))
  try {
    await run()
  } catch (error) {
    reportError(error)
  } finally {
    update(id, () => ({ sending: false }))
  }
}

export const send = (id: string, paths: string[], files: FileStatus[]) =>
  exclusive(id, () => commit(id, paths, files))

export const receiveFiles = (id: string, paths: string[]) =>
  exclusive(id, async () => {
    await receive(id, paths)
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
export async function unlock(id: string, paths: string[], allowModified: boolean) {
  try {
    await call('locks.release', {
      workspace_id: id,
      paths,
      allow_modified: allowModified,
      force_others: false,
    })
  } catch (error) {
    if (error instanceof AgentError && error.code === 'LOCAL_CHANGES_PRESENT') return false
    reportError(error)
  }
  return true
}
