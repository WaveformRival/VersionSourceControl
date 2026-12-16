// The tab «Блокировки» (05 §8).
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { useLocks, useRepos } from '../api/hooks'
import type { Lock, WorkspaceInfo } from '../api/types'
import { unlock } from '../changes/actions'
import { ConfirmDialog, PathList } from '../components/ConfirmDialog'
import { Button } from '../components/ui/button'
import { inputClass } from '../components/ui/field'
import { VirtualList } from '../components/VirtualList'
import { canForce, filterLocks, type LockFilter } from '../files/model'
import { exactTime, relativeTime } from '../history/model'
import { cn } from '../lib/utils'

const filters: LockFilter[] = ['all', 'mine', 'others']
const none: Lock[] = []

interface Question {
  lock: Lock
  /** The lock of another user, or my own on a changed file. */
  force: boolean
}

export function Locks({ workspace }: { workspace: WorkspaceInfo }) {
  const { t, i18n } = useTranslation()
  const id = workspace.id
  const query = useLocks(id)
  const role = useRepos(workspace.server_url).data?.repos.find(
    (r) => r.name === workspace.repo,
  )?.my_role
  const [filter, setFilter] = useState<LockFilter>('all')
  const [search, setSearch] = useState('')
  const [question, setQuestion] = useState<Question | null>(null)

  const all = query.data?.locks ?? none
  const locks = useMemo(
    () => filterLocks(all, filter, search, workspace.user_login),
    [all, filter, search, workspace.user_login],
  )

  if (query.isPending) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  if (query.error) {
    return <p className="p-6 text-red-600">{errorText(t, toAgentError(query.error))}</p>
  }

  const release = async (lock: Lock) => {
    if (!(await unlock(id, [lock.path], false))) setQuestion({ lock, force: false })
  }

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
        <div role="group" aria-label={t('locks.filter')} className="flex gap-1">
          {filters.map((name) => (
            <Button
              key={name}
              variant={name === filter ? 'outline' : 'ghost'}
              size="sm"
              aria-pressed={name === filter}
              onClick={() => setFilter(name)}
            >
              {t(`locks.${name}`)}
            </Button>
          ))}
        </div>
      </div>
      {locks.length === 0 ? (
        <p className="p-6 text-zinc-500">{t('locks.empty')}</p>
      ) : (
        <VirtualList count={locks.length} rowHeight={48} keyOf={(i) => locks[i].path}>
          {(i) => {
            const lock = locks[i]
            const mine = lock.owner.login === workspace.user_login
            return (
              <div className="flex h-full items-center gap-3 px-3 hover:bg-zinc-100 dark:hover:bg-zinc-900">
                <div className="min-w-0 flex-1">
                  <div className="truncate" title={lock.path}>
                    {lock.path}
                  </div>
                  <div className="truncate text-xs text-zinc-500">
                    <b className={cn(!mine && 'text-red-600')}>{lock.owner.display_name}</b> ·{' '}
                    {lock.host_name} · {lock.branch} ·{' '}
                    <span title={exactTime(lock.created_at, i18n.language)}>
                      {relativeTime(lock.created_at, i18n.language)}
                    </span>
                    {lock.comment && ` · ${lock.comment}`}
                  </div>
                </div>
                {mine ? (
                  <Button variant="outline" size="sm" onClick={() => void release(lock)}>
                    {t('locks.release')}
                  </Button>
                ) : (
                  canForce(role) && (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => setQuestion({ lock, force: true })}
                    >
                      {t('locks.force')}
                    </Button>
                  )
                )}
              </div>
            )
          }}
        </VirtualList>
      )}
      {question && (
        <ConfirmDialog
          title={t(question.force ? 'locks.forceTitle' : 'unlockModified.title')}
          description={
            question.force
              ? t('locks.forceText', { name: question.lock.owner.display_name })
              : t('unlockModified.text')
          }
          confirm={t(question.force ? 'locks.force' : 'menu.unlock')}
          onClose={() => setQuestion(null)}
          // A change of my copy does not matter for the lock of another user.
          onConfirm={() => void unlock(id, [question.lock.path], true, question.force)}
        >
          <PathList lines={[question.lock.path]} />
        </ConfirmDialog>
      )}
    </div>
  )
}
