// The data of the administration: every request goes through server.call (05 §12).
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { call, serverCall } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { useServers } from '../api/hooks'
import { keys } from '../api/keys'
import type { ReposResult } from '../api/types'
import { adminServers } from './model'

export function useAdminServers() {
  const servers = useServers().data?.servers ?? []
  const repos = useQueries({
    queries: servers.map((s) => ({
      queryKey: keys.repos(s.url),
      queryFn: () => call<ReposResult>('repos.list', { server_url: s.url }),
      enabled: s.user !== null && !s.user.is_admin,
    })),
  })
  return adminServers(
    servers,
    repos.map((r) => r.data?.repos),
  )
}

export const useAdminData = <T>(url: string, what: string[], path: string, poll?: number) =>
  useQuery({
    queryKey: keys.admin(url, ...what),
    queryFn: () => serverCall<T>(url, 'GET', path),
    refetchInterval: poll,
  })

/**
 * A change on the server. A failure is told in a toast; after any answer the
 * lists of this server are read again.
 */
export function useAdminAction(url: string) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (request: {
      method: string
      path: string
      body?: object
      query?: Record<string, string>
    }) => serverCall<unknown>(url, request.method, request.path, request.body, request.query),
    onError: (error) => toast.error(errorText(t, toAgentError(error))),
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.admin(url) }),
        queryClient.invalidateQueries({ queryKey: keys.repos(url) }),
      ]),
  })
}
