// The tab «История» (05 §7): the commits of the branch, or of one file.
import { X } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { useHistory } from '../api/hooks'
import type { WorkspaceInfo } from '../api/types'
import { CommitDetails } from '../components/history/CommitDetails'
import { Button } from '../components/ui/button'
import { VirtualList } from '../components/VirtualList'
import { exactTime, firstLine, relativeTime } from '../history/model'
import { cn } from '../lib/utils'
import { useRouter } from '../router'

export function History({ workspace, path }: { workspace: WorkspaceInfo; path?: string }) {
  const { t, i18n } = useTranslation()
  const go = useRouter((s) => s.go)
  const query = useHistory(workspace.id, path)
  const [chosen, setChosen] = useState<number | null>(null)

  const { hasNextPage, isFetchingNextPage, fetchNextPage, refetch } = query
  const more = useCallback(() => {
    if (hasNextPage && !isFetchingNextPage) void fetchNextPage()
  }, [hasNextPage, isFetchingNextPage, fetchNextPage])
  // «У вас эта версия» moves when versions are received.
  useEffect(() => {
    if (path) void refetch()
  }, [path, workspace.incoming_count, refetch])

  if (query.isPending) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  if (query.error) {
    return <p className="p-6 text-red-600">{errorText(t, toAgentError(query.error))}</p>
  }

  const commits = query.data.pages.flatMap((p) => p.commits)
  const have = query.data.pages[0].have_commit
  const selected = commits.find((c) => c.id === chosen)?.id ?? commits.at(0)?.id

  return (
    <div className="flex h-full flex-col">
      {path && (
        <div className="flex items-center gap-2 border-b border-zinc-200 px-3 py-1 dark:border-zinc-800">
          <span className="min-w-0 flex-1 truncate">{t('history.ofFile', { path })}</span>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => go({ page: 'workspace', id: workspace.id, tab: 'history' })}
          >
            <X />
            {t('history.all')}
          </Button>
        </div>
      )}
      {commits.length === 0 ? (
        <p className="p-6 text-zinc-500">{t('history.empty')}</p>
      ) : (
        <div className="flex min-h-0 flex-1">
          <div className="flex w-2/5 min-w-64 flex-col border-r border-zinc-200 dark:border-zinc-800">
            <VirtualList
              count={commits.length}
              rowHeight={52}
              keyOf={(i) => commits[i].id}
              onEnd={more}
            >
              {(i) => {
                const c = commits[i]
                return (
                  <button
                    aria-current={c.id === selected}
                    className={cn(
                      'h-full w-full px-3 text-left hover:bg-zinc-100 dark:hover:bg-zinc-900',
                      c.id === selected && 'bg-zinc-200 dark:bg-zinc-800',
                    )}
                    onClick={() => setChosen(c.id)}
                  >
                    <span className="flex gap-2">
                      <b>#{c.id}</b>
                      <span className="min-w-0 flex-1 truncate">{firstLine(c.message)}</span>
                    </span>
                    <span className="flex gap-2 text-xs text-zinc-500">
                      <span className="min-w-0 truncate">{c.author.display_name}</span>
                      <span
                        className="whitespace-nowrap"
                        title={exactTime(c.created_at, i18n.language)}
                      >
                        {relativeTime(c.created_at, i18n.language)}
                      </span>
                      <span className="flex-1 text-right whitespace-nowrap">
                        {c.id === have ? (
                          <b className="text-sky-600">{t('history.have')}</b>
                        ) : (
                          t('history.files', { count: c.change_count })
                        )}
                      </span>
                    </span>
                  </button>
                )
              }}
            </VirtualList>
          </div>
          <div className="min-w-0 flex-1">
            {selected !== undefined && (
              <CommitDetails
                key={selected}
                workspace={workspace}
                commitId={selected}
                initialFilter={path ?? ''}
              />
            )}
          </div>
        </div>
      )}
    </div>
  )
}
