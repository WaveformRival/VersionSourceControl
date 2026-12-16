// The tab «Файлы» (05 §8): a tree that reads a folder when it is opened.
import { useQueries } from '@tanstack/react-query'
import { ChevronDown, ChevronRight, Folder } from 'lucide-react'
import { type ComponentProps, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { dirStatusQuery } from '../api/hooks'
import type { FileStatus, StatusResult, WorkspaceInfo } from '../api/types'
import { receiveFiles, unlock } from '../changes/actions'
import { FileMenu } from '../components/changes/FileMenu'
import { RevertDialog } from '../components/changes/RevertDialog'
import { ConfirmDialog, PathList } from '../components/ConfirmDialog'
import { FileStatusIcon } from '../components/FileStatusIcon'
import { LockBadge } from '../components/LockBadge'
import { VirtualList } from '../components/VirtualList'
import { treeRows, type TreeRow } from '../files/model'
import { formatBytes } from '../lib/format'

const indent = (depth: number) => ({ paddingLeft: `${0.75 + depth * 1.25}rem` })
const columns = {
  status: 'w-40 shrink-0 truncate text-xs',
  lock: 'w-32 shrink-0 truncate',
  size: 'w-20 shrink-0 text-right text-xs text-zinc-500',
  version: 'w-24 shrink-0 text-right text-xs text-zinc-500',
}

function FileRow({
  file,
  depth,
  workspaceId,
  ...props
}: ComponentProps<'div'> & { file: FileStatus; depth: number; workspaceId: string }) {
  const { t } = useTranslation()
  const remote = file.remote !== 'current' && file.remote !== 'none' && file.remote !== 'unknown'
  return (
    <div
      {...props}
      className="flex h-full items-center gap-2 pr-3 hover:bg-zinc-100 dark:hover:bg-zinc-900"
      style={indent(depth)}
    >
      <span className="w-4 shrink-0" />
      <span className="min-w-0 flex-1 truncate" title={file.path}>
        {file.path.slice(file.path.lastIndexOf('/') + 1)}
      </span>
      <span className={`${columns.status} flex items-center gap-1`}>
        <FileStatusIcon local={file.local} />
        {remote && <span className="text-amber-600">{t(`remote.${file.remote}`)}</span>}
      </span>
      <span className={columns.lock}>
        {file.lock && <LockBadge lock={file.lock} workspaceId={workspaceId} />}
      </span>
      <span className={columns.size}>{formatBytes(file.size)}</span>
      <span className={columns.version}>
        {file.have_commit === null ? '—' : `#${file.have_commit}`} /{' '}
        {file.head_commit === null ? '—' : `#${file.head_commit}`}
      </span>
    </div>
  )
}

export function Files({ workspace }: { workspace: WorkspaceInfo }) {
  const { t } = useTranslation()
  const id = workspace.id
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set())
  const [reverting, setReverting] = useState<FileStatus[] | null>(null)
  const [unlocking, setUnlocking] = useState<string[] | null>(null)

  // The root and every open folder; a closed one keeps its answer in the cache.
  const dirs = ['', ...open]
  const queries = useQueries({ queries: dirs.map((dir) => dirStatusQuery(id, dir)) })
  const listings = new Map<string, StatusResult | undefined>(
    dirs.map((dir, i) => [dir, queries[i].data]),
  )
  const failed = queries.find((q) => q.error)?.error
  const rows = treeRows((dir) => listings.get(dir), open)

  if (failed) return <p className="p-6 text-red-600">{errorText(t, toAgentError(failed))}</p>

  const toggle = (path: string) => {
    const next = new Set(open)
    if (!next.delete(path)) next.add(path)
    setOpen(next)
  }

  const draw = (row: TreeRow) => {
    if (row.kind === 'loading') {
      return (
        <div className="flex h-full items-center text-zinc-500" style={indent(row.depth)}>
          {t('common.loading')}
        </div>
      )
    }
    if (row.kind === 'dir') {
      return (
        <button
          className="flex h-full w-full items-center gap-2 pr-3 text-left hover:bg-zinc-100 dark:hover:bg-zinc-900"
          style={indent(row.depth)}
          aria-expanded={row.open}
          onClick={() => toggle(row.path)}
        >
          {row.open ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
          <Folder className="size-4 text-zinc-500" />
          <span className="truncate font-medium">{row.name}</span>
        </button>
      )
    }
    return (
      <FileMenu
        workspaceId={id}
        file={row.file}
        targets={() => [row.file]}
        onRevert={setReverting}
        onUnlockModified={setUnlocking}
        onReceive={(paths) => void receiveFiles(id, paths)}
      >
        <FileRow file={row.file} depth={row.depth} workspaceId={id} />
      </FileMenu>
    )
  }

  const empty = rows.length === 0
  return (
    <div className="flex h-full flex-col">
      <div className="flex gap-2 border-b border-zinc-200 py-1 pr-3 pl-9 text-xs font-semibold text-zinc-500 dark:border-zinc-800">
        <span className="flex-1">{t('files.name')}</span>
        <span className="w-40 shrink-0">{t('files.status')}</span>
        <span className="w-32 shrink-0">{t('files.lock')}</span>
        <span className="w-20 shrink-0 text-right">{t('files.size')}</span>
        <span className="w-24 shrink-0 text-right">{t('files.version')}</span>
      </div>
      {empty ? (
        <p className="p-6 text-zinc-500">{t('files.empty')}</p>
      ) : (
        <VirtualList
          count={rows.length}
          rowHeight={30}
          keyOf={(i) => {
            const row = rows[i]
            return row.kind === 'file' ? `file:${row.file.path}` : `${row.kind}:${row.path}`
          }}
        >
          {(i) => draw(rows[i])}
        </VirtualList>
      )}
      {reverting && (
        <RevertDialog workspaceId={id} files={reverting} onClose={() => setReverting(null)} />
      )}
      {unlocking && (
        <ConfirmDialog
          title={t('unlockModified.title')}
          description={t('unlockModified.text')}
          confirm={t('menu.unlock')}
          onClose={() => setUnlocking(null)}
          onConfirm={() => void unlock(id, unlocking, true)}
        >
          <PathList lines={unlocking} />
        </ConfirmDialog>
      )}
    </div>
  )
}
