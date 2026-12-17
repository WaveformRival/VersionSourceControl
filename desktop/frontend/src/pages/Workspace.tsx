import { Download, FolderOpen, RefreshCw, ShieldCheck, Trash2 } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SystemService } from '../../bindings/avcs/desktop/services'
import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { useWorkspaces } from '../api/hooks'
import type { WorkspaceInfo } from '../api/types'
import { receiveFiles } from '../changes/actions'
import { BranchPicker } from '../components/branches/BranchPicker'
import { FailureDialog } from '../components/changes/FailureDialog'
import { RemoveWorkspaceDialog } from '../components/RemoveWorkspaceDialog'
import { Button } from '../components/ui/button'
import { cn } from '../lib/utils'
import { tabs, useRouter, type Tab } from '../router'
import { emptyDraft, useChangesStore } from '../store/changes'
import { Changes } from './Changes'
import { Files } from './Files'
import { History } from './History'
import { Incoming } from './Incoming'
import { Locks } from './Locks'

function Header({ workspace: w }: { workspace: WorkspaceInfo }) {
  const { t } = useTranslation()
  const [removing, setRemoving] = useState(false)
  const report = useCallback(
    (error: unknown) => toast.error(errorText(t, toAgentError(error))),
    [t],
  )
  const refresh = useCallback(() => {
    call('workspace.refresh', { workspace_id: w.id, op_id: crypto.randomUUID() }).catch(report)
  }, [w.id, report])
  // After a loss of power a file may hold other bytes under the old size and time (05 §2).
  const verify = useCallback(() => {
    call('workspace.refresh', { workspace_id: w.id, rehash: true, op_id: crypto.randomUUID() })
      .then(() => toast.success(t('workspace.verified')))
      .catch(report)
  }, [w.id, report, t])

  const running = useChangesStore((s) => (s.drafts[w.id] ?? emptyDraft).running)
  const busy = running || w.busy_op !== null
  const receive = useCallback(() => {
    if (!busy) void receiveFiles(w.id)
  }, [w.id, busy])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'F5') refresh()
      else if (e.ctrlKey && e.shiftKey && e.code === 'KeyS') receive()
      else return
      e.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [refresh, receive])

  return (
    <header className="flex items-center gap-3 border-b border-zinc-200 px-4 py-2 dark:border-zinc-800">
      <div className="min-w-0 flex-1">
        <div className="truncate font-semibold">
          {w.name} ▸ {w.repo}
        </div>
        <div className="truncate text-xs text-zinc-500">{w.root_path}</div>
      </div>
      <Button
        variant="ghost"
        size="icon"
        title={t('workspace.openFolder')}
        onClick={() => SystemService.OpenInExplorer(w.root_path).catch(report)}
      >
        <FolderOpen />
      </Button>
      <BranchPicker workspace={w} busy={busy} />
      <Button variant="outline" size="sm" onClick={refresh}>
        <RefreshCw className={cn(w.scan_state === 'scanning' && 'animate-spin')} />
        {t('workspace.refresh')}
      </Button>
      <Button variant="ghost" size="icon" title={t('workspace.verify')} onClick={verify}>
        <ShieldCheck />
      </Button>
      <Button size="sm" disabled={busy} title="Ctrl+Shift+S" onClick={receive}>
        <Download />
        {t('workspace.receive')}
        {w.incoming_count > 0 && ` (${w.incoming_count})`}
      </Button>
      <Button
        variant="ghost"
        size="icon"
        title={t('remove.open')}
        onClick={() => setRemoving(true)}
      >
        <Trash2 />
      </Button>
      {removing && <RemoveWorkspaceDialog workspace={w} onClose={() => setRemoving(false)} />}
    </header>
  )
}

export function Workspace({ id, tab, path }: { id?: string; tab: Tab; path?: string }) {
  const { t } = useTranslation()
  const go = useRouter((s) => s.go)
  const list = useWorkspaces().data?.workspaces ?? []
  const workspace = list.find((w) => w.id === id) ?? list[0]
  const failure = useChangesStore((s) => (workspace ? s.drafts[workspace.id]?.failure : null))
  const update = useChangesStore((s) => s.update)

  if (!workspace) return <p className="p-6 text-zinc-500">{t('workspace.select')}</p>
  const counts: Partial<Record<Tab, number>> = {
    changes: workspace.change_count,
    incoming: workspace.incoming_count,
  }
  return (
    <div className="flex h-full flex-col">
      <Header workspace={workspace} />
      {workspace.connection === 'offline' && (
        <p className="bg-amber-100 px-4 py-2 text-amber-900 dark:bg-amber-950 dark:text-amber-200">
          {t('workspace.offline')}
        </p>
      )}
      <div role="tablist" className="flex gap-1 border-b border-zinc-200 px-2 dark:border-zinc-800">
        {tabs.map((name) => (
          <button
            key={name}
            role="tab"
            aria-selected={name === tab}
            className={cn(
              'border-b-2 border-transparent px-3 py-2',
              name === tab && 'border-sky-600 font-medium',
            )}
            onClick={() => go({ page: 'workspace', id: workspace.id, tab: name })}
          >
            {t(`tabs.${name}`)}
            {counts[name] ? ` (${counts[name]})` : ''}
          </button>
        ))}
      </div>
      <div role="tabpanel" className="min-h-0 flex-1 overflow-auto">
        {tab === 'changes' && <Changes key={workspace.id} workspace={workspace} />}
        {tab === 'incoming' && <Incoming key={workspace.id} workspace={workspace} />}
        {tab === 'history' && (
          <History key={`${workspace.id}:${path}`} workspace={workspace} path={path} />
        )}
        {tab === 'files' && <Files key={workspace.id} workspace={workspace} />}
        {tab === 'locks' && <Locks key={workspace.id} workspace={workspace} />}
      </div>
      {failure && (
        <FailureDialog
          failure={failure}
          onClose={() => update(workspace.id, () => ({ failure: null }))}
        />
      )}
    </div>
  )
}
