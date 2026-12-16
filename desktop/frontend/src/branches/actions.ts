// Switching and making branches (05 §10). A switch with local changes is
// refused with the list of the files.
import type { QueryClient } from '@tanstack/react-query'

import { call } from '../api/agent'
import { toAgentError } from '../api/errors'
import { keys } from '../api/keys'
import type { Branch, SyncResult } from '../api/types'
import { exclusive, reportError, showFailure } from '../changes/actions'
import i18n from '../i18n'
import { useChangesStore } from '../store/changes'
import { syncProblem } from '../sync/model'

function refresh(queryClient: QueryClient, id: string) {
  void queryClient.invalidateQueries({ queryKey: keys.workspaces })
  void queryClient.invalidateQueries({ queryKey: keys.branches(id) })
  void queryClient.invalidateQueries({ queryKey: keys.history(id) })
}

export const switchBranch = (queryClient: QueryClient, id: string, name: string) =>
  exclusive(id, async () => {
    try {
      const result = await call<SyncResult>('branches.switch', {
        workspace_id: id,
        name,
        op_id: crypto.randomUUID(),
      })
      const problem = syncProblem(result)
      if (problem) {
        const failure = {
          code: problem.code,
          text:
            problem.code === 'FILE_IN_USE'
              ? i18n.t('changes.inUse', { count: problem.count })
              : i18n.t('changes.notReceived'),
          lines: problem.lines,
        }
        useChangesStore.getState().update(id, () => ({ failure }))
      }
    } catch (error) {
      showFailure(id, error, [])
    } finally {
      refresh(queryClient, id)
    }
  })

/** Returns false when the dialog should stay open for another try. */
export async function createBranch(
  queryClient: QueryClient,
  id: string,
  name: string,
  from: number | undefined,
  andSwitch: boolean,
): Promise<boolean> {
  try {
    await call<Branch>('branches.create', {
      workspace_id: id,
      name,
      from_commit_id: from,
      switch: andSwitch,
    })
    refresh(queryClient, id)
    return true
  } catch (error) {
    if (toAgentError(error).code === 'LOCAL_CHANGES_PRESENT') {
      showFailure(id, error, [])
      return true
    }
    reportError(error)
    return false
  }
}
