// «Разрешить…»: the conflicted files with the two versions of each (05 §9).
import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { call } from '../../api/agent'
import { keys } from '../../api/keys'
import type { FileStatus, HistoryCommitResult } from '../../api/types'
import { keepCopyAndTake, resolve } from '../../conflicts/actions'
import { canKeepCopy, deletedOnServer, hasBinary, orderConflicts } from '../../conflicts/model'
import { formatBytes } from '../../lib/format'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'
import { VirtualList } from '../VirtualList'

const rowHeight = 176

/** The author of the version of the server; the conflict names only the commit. */
const useAuthor = (id: string, commitId: number | null) =>
  useQuery({
    queryKey: [...keys.commit(id, commitId ?? 0), 'author'],
    queryFn: () =>
      call<HistoryCommitResult>('history.commit', {
        workspace_id: id,
        commit_id: commitId,
        limit: 1,
      }),
    enabled: commitId !== null,
    select: ({ commit }) => commit.author.display_name,
  })

function Card({ id, file, busy }: { id: string; file: FileStatus; busy: boolean }) {
  const { t } = useTranslation()
  const conflict = file.conflict
  const commit = conflict?.server_commit ?? null
  const author = useAuthor(id, commit).data
  if (!conflict) return null
  const server = [commit === null ? null : `#${commit}`, author].filter(Boolean).join(', ')
  return (
    <div className="h-full space-y-1 border-b border-zinc-200 py-2 dark:border-zinc-800">
      <p className="truncate" title={file.path}>
        <b className="font-medium">{file.path}</b>
      </p>
      <p className="text-red-600">{t(`conflict.${conflict.kind}`)}</p>
      <p className="truncate text-xs text-zinc-500">
        {t('resolve.mineVersion')}:{' '}
        {canKeepCopy(file) ? formatBytes(file.size) : t('resolve.deleted')}
        {' · '}
        {t('resolve.serverVersion')}: {server}
        {/* A deleted file may come without the commit that deleted it. */}
        {deletedOnServer(file) && (server ? ` (${t('resolve.deleted')})` : t('resolve.deleted'))}
      </p>
      <div className="flex flex-wrap gap-2 pt-1">
        <Button
          variant="outline"
          size="sm"
          disabled={busy}
          onClick={() => void resolve(id, file.path, 'mine')}
        >
          {t('resolve.mine')}
        </Button>
        <Button
          variant="outline"
          size="sm"
          disabled={busy}
          onClick={() => void resolve(id, file.path, 'theirs')}
        >
          {t('resolve.theirs')}
        </Button>
        {canKeepCopy(file) && (
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void keepCopyAndTake(id, file)}
          >
            {t('resolve.copy')}
          </Button>
        )}
      </div>
    </div>
  )
}

export function ConflictDialog({
  workspaceId,
  files,
  first,
  busy,
  onClose,
}: {
  workspaceId: string
  files: FileStatus[]
  first: string
  busy: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const ordered = useMemo(() => orderConflicts(files, first), [files, first])
  const done = files.length === 0
  useEffect(() => {
    if (done) onClose()
  }, [done, onClose])
  return (
    <Dialog
      title={t('resolve.title', { count: files.length })}
      description={hasBinary(files) ? t('resolve.binary') : undefined}
      onClose={onClose}
    >
      <div
        className="flex flex-col"
        style={{ height: `min(${ordered.length * rowHeight}px, 55vh)` }}
      >
        <VirtualList count={ordered.length} rowHeight={rowHeight} keyOf={(i) => ordered[i].path}>
          {(i) => <Card id={workspaceId} file={ordered[i]} busy={busy} />}
        </VirtualList>
      </div>
      <div className="flex justify-end">
        <Button variant="outline" onClick={onClose}>
          {t('common.close')}
        </Button>
      </div>
    </Dialog>
  )
}
