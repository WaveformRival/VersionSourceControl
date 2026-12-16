// The tab «Изменения» (05 §5).
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { useChanges } from '../api/hooks'
import type { FileStatus, WorkspaceInfo } from '../api/types'
import { unlock } from '../changes/actions'
import { buildRows, type Grouping, matches } from '../changes/model'
import { ChangesList } from '../components/changes/ChangesList'
import { CommitPanel } from '../components/changes/CommitPanel'
import { RevertDialog } from '../components/changes/RevertDialog'
import { ConfirmDialog, PathList } from '../components/ConfirmDialog'
import { ConflictDialog } from '../components/conflicts/ConflictDialog'
import { Button } from '../components/ui/button'
import { inputClass } from '../components/ui/field'
import { cn } from '../lib/utils'
import { emptyDraft, useChangesStore } from '../store/changes'

const groupings: Grouping[] = ['list', 'folders', 'levels']
const none: FileStatus[] = []

export function Changes({ workspace }: { workspace: WorkspaceInfo }) {
  const { t } = useTranslation()
  const id = workspace.id
  const query = useChanges(id)
  const { grouping, setGrouping, select, update } = useChangesStore()
  const draft = useChangesStore((s) => s.drafts[id] ?? emptyDraft)
  const [search, setSearch] = useState('')
  const [reverting, setReverting] = useState<FileStatus[] | null>(null)
  const [unlocking, setUnlocking] = useState<string[] | null>(null)

  const [resolving, setResolving] = useState<string | null>(null)
  const closeResolving = useCallback(() => setResolving(null), [])

  const changes = query.data?.changes ?? none
  const excluded = query.data?.excluded ?? none
  const conflicts = query.data?.conflicts ?? none
  const rows = useMemo(
    () =>
      buildRows({
        conflicts,
        changes,
        excluded,
        grouping,
        search,
        toggled: draft.toggled,
      }),
    [conflicts, changes, excluded, grouping, search, draft.toggled],
  )
  const selected = useMemo(
    () => changes.filter((f) => draft.selected.has(f.path)),
    [changes, draft.selected],
  )

  // The menu of a checked file works on all checked files. The rows are
  // memoized, so the function reads the latest selection by a ref.
  const checked = useRef(selected)
  useEffect(() => {
    checked.current = selected
  }, [selected])
  const targets = useCallback((file: FileStatus) => {
    const all = checked.current
    return all.some((f) => f.path === file.path) ? all : [file]
  }, [])

  if (query.isPending) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  if (query.error) {
    return <p className="p-6 text-red-600">{errorText(t, toAgentError(query.error))}</p>
  }

  const empty = changes.length + excluded.length + conflicts.length === 0
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 px-3 py-2">
        <input
          type="search"
          className={cn(inputClass, 'h-8 max-w-64')}
          placeholder={t('changes.search')}
          aria-label={t('changes.search')}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <Button
          variant="ghost"
          size="sm"
          onClick={() =>
            select(
              id,
              changes.filter((f) => matches(f, search)).map((f) => f.path),
              true,
            )
          }
        >
          {t('changes.selectAll')}
        </Button>
        <Button
          variant="ghost"
          size="sm"
          onClick={() => update(id, () => ({ selected: new Set<string>() }))}
        >
          {t('changes.selectNone')}
        </Button>
        <span className="flex-1" />
        <div role="group" aria-label={t('changes.grouping')} className="flex gap-1">
          {groupings.map((name) => (
            <Button
              key={name}
              variant={name === grouping ? 'outline' : 'ghost'}
              size="sm"
              aria-pressed={name === grouping}
              onClick={() => setGrouping(name)}
            >
              {t(`changes.group.${name}`)}
            </Button>
          ))}
        </div>
      </div>
      {empty ? (
        <p className="flex-1 p-6 text-zinc-500">{t('changes.empty')}</p>
      ) : (
        <ChangesList
          rows={rows}
          selected={draft.selected}
          workspaceId={id}
          targets={targets}
          onRevert={setReverting}
          onUnlockModified={setUnlocking}
          onResolve={setResolving}
        />
      )}
      <CommitPanel
        workspaceId={id}
        files={changes}
        selected={selected}
        busy={workspace.busy_op !== null}
      />
      {reverting && (
        <RevertDialog workspaceId={id} files={reverting} onClose={() => setReverting(null)} />
      )}
      {resolving !== null && (
        <ConflictDialog
          workspaceId={id}
          files={conflicts}
          first={resolving}
          busy={draft.running || workspace.busy_op !== null}
          onClose={closeResolving}
        />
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
