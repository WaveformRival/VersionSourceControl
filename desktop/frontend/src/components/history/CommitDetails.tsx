// The right part of the tab «История»: one commit and its changes (05 §7).
import { MoreHorizontal } from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../../api/errors'
import { useCommit, useLocks } from '../../api/hooks'
import type { Change, ChangeAction, LocalState, WorkspaceInfo } from '../../api/types'
import { reportError } from '../../changes/actions'
import { splitPath } from '../../changes/model'
import {
  fileStatus,
  openVersion,
  restoreVersion,
  saveVersion,
  type Version,
} from '../../history/actions'
import { exactTime, filterChanges, hasVersion, lockOfOther } from '../../history/model'
import { formatBytes } from '../../lib/format'
import { useRouter } from '../../router'
import { ConfirmDialog, PathList } from '../ConfirmDialog'
import { FileStatusIcon } from '../FileStatusIcon'
import { Button } from '../ui/button'
import { inputClass } from '../ui/field'
import { VirtualList } from '../VirtualList'

const marks: Record<ChangeAction, LocalState> = {
  add: 'added',
  modify: 'modified',
  delete: 'deleted',
}
const menuClass =
  'z-50 min-w-60 rounded-md border border-zinc-300 bg-white p-1 text-sm shadow-lg dark:border-zinc-700 dark:bg-zinc-900'
const itemClass =
  'cursor-default rounded px-3 py-1 outline-none data-[disabled]:opacity-40 data-[highlighted]:bg-sky-600 data-[highlighted]:text-white'

interface Action {
  key: 'open' | 'save' | 'restore' | 'fileHistory'
  disabled: boolean
  title?: string
  run: () => void
}

function ChangeRow({ change, actions }: { change: Change; actions: () => Action[] }) {
  const { t } = useTranslation()
  const { folder, name } = splitPath(change.path)
  const items = (Item: typeof ContextMenu.Item) =>
    actions().map((a) => (
      <Item
        key={a.key}
        disabled={a.disabled}
        title={a.title}
        onSelect={a.run}
        className={itemClass}
      >
        {t(`history.${a.key}`)}
      </Item>
    ))
  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger asChild>
        <div className="flex h-full items-center gap-2 px-3 hover:bg-zinc-100 dark:hover:bg-zinc-900">
          <FileStatusIcon local={marks[change.action]} />
          <span className="min-w-0 flex-1 truncate" title={change.path}>
            <b className="font-medium">{name}</b>
            <span className="ml-2 text-xs text-zinc-500">{folder}</span>
            {change.moved_from && (
              <span className="ml-2 text-xs text-zinc-500">
                {t('history.movedFrom', { path: change.moved_from })}
              </span>
            )}
          </span>
          <span className="w-20 shrink-0 text-right text-xs text-zinc-500">
            {hasVersion(change) && formatBytes(change.size)}
          </span>
          <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
              <Button variant="ghost" size="icon" aria-label={t('history.actions')}>
                <MoreHorizontal />
              </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content align="end" className={menuClass}>
                <Lazy draw={() => items(DropdownMenu.Item)} />
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </div>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className={menuClass}>
          <Lazy draw={() => items(ContextMenu.Item)} />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

// Called only while a menu is open.
function Lazy({ draw }: { draw: () => React.ReactNode }) {
  return <>{draw()}</>
}

interface Restore {
  version: Version
  /** The file has changes that the old version would replace. */
  changed: boolean
}

export function CommitDetails({
  workspace,
  commitId,
  initialFilter,
}: {
  workspace: WorkspaceInfo
  commitId: number
  initialFilter: string
}) {
  const { t, i18n } = useTranslation()
  const go = useRouter((s) => s.go)
  const query = useCommit(workspace.id, commitId)
  const locks = useLocks(workspace.id).data?.locks ?? []
  const [filter, setFilter] = useState(initialFilter)
  const [restore, setRestore] = useState<Restore | null>(null)

  const { hasNextPage, isFetchingNextPage, fetchNextPage } = query
  const more = useCallback(() => {
    if (hasNextPage && !isFetchingNextPage) void fetchNextPage()
  }, [hasNextPage, isFetchingNextPage, fetchNextPage])
  // A search looks through all changes, not only the pages that were scrolled to.
  useEffect(() => {
    if (filter.trim()) more()
  }, [filter, more, query.data])

  if (query.isPending) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  if (query.error) {
    return <p className="p-6 text-red-600">{errorText(t, toAgentError(query.error))}</p>
  }

  const { commit, total } = query.data.pages[0]
  const changes = filterChanges(
    query.data.pages.flatMap((p) => p.changes),
    filter,
  )

  const actions = (change: Change) => (): Action[] => {
    const version = { workspaceId: workspace.id, path: change.path, commitId }
    const absent = !hasVersion(change)
    const lock = lockOfOther(change.path, locks, workspace.user_login)
    return [
      { key: 'open', disabled: absent, run: () => void openVersion(version) },
      { key: 'save', disabled: absent, run: () => void saveVersion(version) },
      {
        key: 'restore',
        disabled: absent || lock !== undefined,
        title: lock && t('lock.other', { name: lock.owner.display_name, host: lock.host_name }),
        run: () =>
          void fileStatus(workspace.id, change.path).then(
            (file) => {
              const changed = file?.local === 'modified' || file?.local === 'added'
              setRestore({ version, changed })
            },
            (error: unknown) => reportError(error),
          ),
      },
      {
        key: 'fileHistory',
        disabled: false,
        run: () => go({ page: 'workspace', id: workspace.id, tab: 'history', path: change.path }),
      },
    ]
  }

  return (
    <div className="flex h-full min-w-0 flex-col">
      <div className="space-y-1 border-b border-zinc-200 p-3 dark:border-zinc-800">
        <div className="text-xs text-zinc-500">
          <b className="text-sm text-inherit">#{commit.id}</b> · {commit.author.display_name} ·{' '}
          {exactTime(commit.created_at, i18n.language)}
          {commit.parents.length > 0 &&
            ` · ${t('history.parents', { list: commit.parents.map((p) => `#${p}`).join(', ') })}`}
        </div>
        <div className="max-h-32 overflow-auto whitespace-pre-wrap">{commit.message}</div>
      </div>
      <div className="flex items-center gap-3 px-3 py-2">
        <input
          type="search"
          className={`${inputClass} h-8 max-w-72`}
          placeholder={t('changes.search')}
          aria-label={t('changes.search')}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
        <span className="text-xs text-zinc-500">{t('history.files', { count: total })}</span>
      </div>
      <VirtualList
        count={changes.length}
        rowHeight={34}
        keyOf={(i) => changes[i].path}
        onEnd={more}
      >
        {(i) => <ChangeRow change={changes[i]} actions={actions(changes[i])} />}
      </VirtualList>
      {restore && (
        <ConfirmDialog
          title={t('history.restoreTitle', { id: restore.version.commitId })}
          description={t(restore.changed ? 'history.restoreLoses' : 'history.restoreText')}
          confirm={t('history.restoreConfirm')}
          onClose={() => setRestore(null)}
          onConfirm={() => void restoreVersion(restore.version, workspace.root_path)}
        >
          <PathList lines={[restore.version.path]} />
        </ConfirmDialog>
      )}
    </div>
  )
}
