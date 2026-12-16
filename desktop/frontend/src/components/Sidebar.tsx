import { Gamepad2, Plus, Settings, Shield } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { useServers, useWorkspaces } from '../api/hooks'
import type { WorkspaceInfo } from '../api/types'
import { cn } from '../lib/utils'
import { useRouter } from '../router'
import { ConnectionDot } from './ConnectionDot'
import { Button } from './ui/button'

interface BadgeProps {
  count: number
  sign: string
  title: string
  className?: string
}

function Badge({ count, sign, title, className }: BadgeProps) {
  if (count === 0) return null
  return (
    <span title={title} className={cn('text-xs text-zinc-500', className)}>
      {count}
      {sign}
    </span>
  )
}

function Item({ workspace: w, active }: { workspace: WorkspaceInfo; active: boolean }) {
  const { t } = useTranslation()
  const go = useRouter((s) => s.go)
  return (
    <button
      className={cn(
        'w-full rounded-md px-2 py-1.5 text-left hover:bg-zinc-200 dark:hover:bg-zinc-800',
        active && 'bg-zinc-200 dark:bg-zinc-800',
      )}
      onClick={() => go({ page: 'workspace', id: w.id, tab: 'changes' })}
    >
      <span className="flex items-center gap-2">
        <ConnectionDot state={w.connection} />
        <span className="min-w-0 flex-1 truncate font-medium">{w.name}</span>
        <Badge count={w.incoming_count} sign="↓" title={t('sidebar.incoming')} />
      </span>
      <span className="flex gap-2 pl-4">
        <span className="min-w-0 flex-1 truncate text-xs text-zinc-500">
          {w.repo}/{w.branch}
        </span>
        <Badge count={w.change_count} sign="✎" title={t('sidebar.changes')} />
        <Badge
          count={w.conflict_count}
          sign="⚠"
          title={t('sidebar.conflicts')}
          className="text-red-600"
        />
        <Badge count={w.my_locks_count} sign="🔒" title={t('sidebar.locks')} />
      </span>
    </button>
  )
}

export function Sidebar() {
  const { t } = useTranslation()
  const { route, go } = useRouter()
  const workspaces = useWorkspaces()
  const servers = useServers()
  const list = workspaces.data?.workspaces ?? []
  const server = servers.data?.servers.find((s) => s.user) ?? servers.data?.servers[0]
  // Maintainers see the administration too; that needs the roles of repos.list (T4.10).
  const isAdmin = servers.data?.servers.some((s) => s.user?.is_admin) ?? false
  // The first copy is shown while none is chosen.
  const shown = route.page === 'workspace' ? (route.id ?? list[0]?.id) : undefined

  return (
    <aside className="flex w-60 shrink-0 flex-col border-r border-zinc-200 bg-zinc-50 dark:border-zinc-800 dark:bg-zinc-900">
      <h2 className="px-3 pt-3 pb-1 text-xs font-semibold text-zinc-500 uppercase">
        {t('sidebar.workspaces')}
      </h2>
      <nav className="min-h-0 flex-1 overflow-y-auto px-1">
        {workspaces.isPending && <p className="px-2 text-zinc-500">{t('common.loading')}</p>}
        {workspaces.error && (
          <p className="px-2 text-red-600">{errorText(t, toAgentError(workspaces.error))}</p>
        )}
        {workspaces.data && list.length === 0 && (
          <p className="px-2 text-zinc-500">{t('sidebar.empty')}</p>
        )}
        {list.map((w) => (
          <Item key={w.id} workspace={w} active={w.id === shown} />
        ))}
        <Button variant="ghost" size="sm" onClick={() => go({ page: 'onboarding' })}>
          <Plus />
          {t('sidebar.add')}
        </Button>
      </nav>
      <div className="flex flex-col items-start border-t border-zinc-200 p-1 dark:border-zinc-800">
        {server?.login && (
          <span className="max-w-full truncate px-2 py-1 text-xs text-zinc-500">
            {server.login} @ {server.name || server.url}
          </span>
        )}
        <Button variant="ghost" size="sm" onClick={() => go({ page: 'settings' })}>
          <Settings />
          {t('sidebar.settings')}
        </Button>
        {isAdmin && (
          <Button variant="ghost" size="sm" onClick={() => go({ page: 'admin' })}>
            <Shield />
            {t('sidebar.admin')}
          </Button>
        )}
        <Button variant="ghost" size="sm" onClick={() => go({ page: 'unreal' })}>
          <Gamepad2 />
          {t('sidebar.unreal')}
        </Button>
      </div>
    </aside>
  )
}
