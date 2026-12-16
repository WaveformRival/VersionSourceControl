import type { QueryClient } from '@tanstack/react-query'

import { keys } from './keys'
import type {
  Notification,
  OpFinishedEvent,
  Progress,
  ServerEventData,
  WorkspaceChangedEvent,
  WorkspaceInfo,
  WorkspacesResult,
} from './types'

/** workspace_changed refreshes a working copy at most this often (05 §1.2). */
export const changedThrottleMs = 300

export interface EventDeps {
  queryClient: QueryClient
  ops: { progress: (p: Progress) => void; finished: (opId: string) => void; clear: () => void }
  notify: (notification: Notification) => void
}

/** Returns the reaction to the events of the agent (the table of 05 §1.2). */
export function createEventHandler({ queryClient, ops, notify }: EventDeps) {
  const invalidate = (queryKey: readonly unknown[]) =>
    void queryClient.invalidateQueries({ queryKey })

  // The working copies that were refreshed lately; true when one changed again.
  const recent = new Map<string, boolean>()
  const refresh = (id: string) => {
    invalidate(keys.changes(id))
    invalidate(keys.incoming(id))
    invalidate(keys.status(id))
    invalidate(keys.locks(id))
  }
  const changed = (id: string) => {
    if (recent.has(id)) {
      recent.set(id, true)
      return
    }
    recent.set(id, false)
    refresh(id)
    setTimeout(() => {
      const again = recent.get(id)
      recent.delete(id)
      if (again) changed(id)
    }, changedThrottleMs)
  }

  return {
    event(event: string, data: unknown) {
      switch (event) {
        case 'workspace_changed':
          changed((data as WorkspaceChangedEvent).workspace_id)
          break
        case 'workspace_info': {
          const info = data as WorkspaceInfo
          queryClient.setQueryData(keys.wsInfo(info.id), info)
          invalidate(keys.workspaces)
          break
        }
        case 'connection':
          invalidate(keys.servers)
          invalidate(keys.workspaces)
          break
        case 'op_progress':
          ops.progress(data as Progress)
          break
        case 'op_finished':
          ops.finished((data as OpFinishedEvent).op_id)
          // A workspace_info sent while it ran says that the copy is busy.
          invalidate(keys.workspaces)
          break
        case 'notification':
          notify(data as Notification)
          break
        case 'server_event': {
          const { server_url, event: e } = data as ServerEventData
          if (e.type !== 'commit.created') break
          const list = queryClient.getQueryData<WorkspacesResult>(keys.workspaces)
          for (const w of list?.workspaces ?? []) {
            if (w.server_url === server_url && w.repo === e.repo) invalidate(keys.history(w.id))
          }
          break
        }
      }
    },
    /** Events were lost while the connection was down: everything is asked again. */
    reconnected() {
      ops.clear()
      void queryClient.invalidateQueries()
    },
  }
}
