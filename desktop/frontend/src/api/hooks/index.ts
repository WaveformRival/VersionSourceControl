import { useInfiniteQuery, useQuery } from '@tanstack/react-query'

import { call } from '../agent'
import { keys } from '../keys'
import type {
  AuthServersResult,
  BranchesResult,
  ChangesResult,
  HistoryCommitResult,
  HistoryListResult,
  IncomingResult,
  LocksResult,
  ReposResult,
  StatusResult,
  WorkspaceInfo,
  WorkspacesResult,
} from '../types'

export const useServers = () =>
  useQuery({
    queryKey: keys.servers,
    queryFn: () => call<AuthServersResult>('auth.servers'),
  })

export const useWorkspaces = () =>
  useQuery({
    queryKey: keys.workspaces,
    queryFn: () => call<WorkspacesResult>('workspace.list'),
  })

export const useWorkspaceInfo = (id: string) =>
  useQuery({
    queryKey: keys.wsInfo(id),
    queryFn: () => call<WorkspaceInfo>('workspace.info', { workspace_id: id }),
  })

export const useChanges = (id: string) =>
  useQuery({
    queryKey: keys.changes(id),
    queryFn: () => call<ChangesResult>('changes.list', { workspace_id: id }),
  })

export const useIncoming = (id: string) =>
  useQuery({
    queryKey: keys.incoming(id),
    queryFn: () => call<IncomingResult>('incoming.list', { workspace_id: id }),
  })

/** A folder of the tree of «Файлы»: the root is read with no paths. */
export const dirStatusQuery = (id: string, dir: string) => ({
  queryKey: keys.status(id, dir),
  queryFn: () =>
    call<StatusResult>('status.get', {
      workspace_id: id,
      paths: dir ? [dir] : [],
      recursive: false,
    }),
})

export const useRepos = (serverUrl: string) =>
  useQuery({
    queryKey: keys.repos(serverUrl),
    queryFn: () => call<ReposResult>('repos.list', { server_url: serverUrl }),
  })

export const useLocks = (id: string) =>
  useQuery({
    queryKey: keys.locks(id),
    queryFn: () => call<LocksResult>('locks.list', { workspace_id: id }),
  })

export const useHistory = (id: string, path?: string) =>
  useInfiniteQuery({
    queryKey: keys.history(id, path),
    queryFn: ({ pageParam }) =>
      call<HistoryListResult>('history.list', { workspace_id: id, path, before: pageParam }),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before ?? undefined,
  })

const changesPage = 1000

export const useCommit = (id: string, commitId: number) =>
  useInfiniteQuery({
    queryKey: keys.commit(id, commitId),
    queryFn: ({ pageParam }) =>
      call<HistoryCommitResult>('history.commit', {
        workspace_id: id,
        commit_id: commitId,
        offset: pageParam,
        limit: changesPage,
      }),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + p.changes.length, 0)
      return loaded < last.total && last.changes.length > 0 ? loaded : undefined
    },
  })

export const useBranches = (id: string) =>
  useQuery({
    queryKey: keys.branches(id),
    queryFn: () => call<BranchesResult>('branches.list', { workspace_id: id }),
  })
