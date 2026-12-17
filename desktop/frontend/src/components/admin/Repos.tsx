// «Репозитории» of the administration (05 §12).
import { useQueries } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAdminAction, useAdminData } from '../../admin/hooks'
import { manages, repoNamePattern } from '../../admin/model'
import { serverCall } from '../../api/agent'
import { keys } from '../../api/keys'
import type { Repo } from '../../api/types'
import { formatBytes } from '../../lib/format'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'
import { Field } from '../ui/field'
import { Loading } from './common'
import { RepoCard } from './RepoCard'

function CreateRepo({
  url,
  onCreated,
  onClose,
}: {
  url: string
  onCreated: (name: string) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [branch, setBranch] = useState('main')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = { name, description, default_branch: branch.trim() }
    action.mutate(
      { method: 'POST', path: '/api/v1/repos', body },
      { onSuccess: () => onCreated(name) },
    )
  }
  return (
    <Dialog title={t('newRepo.title')} onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <Field
          label={t('newRepo.name')}
          value={name}
          required
          pattern={repoNamePattern.source}
          title={t('admin.repos.nameRule')}
          onChange={(e) => setName(e.target.value)}
        />
        <p className="text-xs text-zinc-500">{t('admin.repos.nameRule')}</p>
        <Field
          label={t('newRepo.description')}
          value={description}
          onChange={(e) => setDescription(e.target.value)}
        />
        <Field
          label={t('admin.repos.defaultBranch')}
          value={branch}
          required
          onChange={(e) => setBranch(e.target.value)}
        />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" disabled={action.isPending}>
            {t('admin.create')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

export function Repos({ url, isAdmin }: { url: string; isAdmin: boolean }) {
  const { t } = useTranslation()
  const repos = useAdminData<{ repos: Repo[] }>(url, ['repos'], '/api/v1/repos')
  const list = repos.data?.repos.filter((r) => manages(r.my_role)) ?? []
  // Only the answer about one repository has its statistics (03 §3).
  const full = useQueries({
    queries: list.map((r) => ({
      queryKey: keys.admin(url, 'repo', r.name),
      queryFn: () => serverCall<Repo>(url, 'GET', `/api/v1/repos/${r.name}`),
    })),
  })
  const [chosen, setChosen] = useState<string>()
  const [creating, setCreating] = useState(false)
  if (!repos.data) return <Loading error={repos.error} />
  const card = full[list.findIndex((r) => r.name === chosen)]
  return (
    <div className="flex min-h-0 flex-1">
      <nav className="w-60 shrink-0 space-y-1 overflow-auto border-r border-zinc-200 p-2 dark:border-zinc-800">
        {isAdmin && (
          <Button size="sm" onClick={() => setCreating(true)}>
            {t('admin.create')}
          </Button>
        )}
        {list.length === 0 && <p className="text-zinc-500">{t('admin.repos.empty')}</p>}
        {list.map((r, i) => {
          const stats = full[i]?.data?.stats
          return (
            <button
              key={r.name}
              className={cn(
                'block w-full rounded-md px-2 py-1 text-left hover:bg-zinc-100 dark:hover:bg-zinc-800',
                r.name === chosen && 'bg-zinc-200 dark:bg-zinc-800',
              )}
              onClick={() => setChosen(r.name)}
            >
              <span className="block truncate font-medium">
                {r.name}
                {r.archived && ` · ${t('admin.repos.archived')}`}
              </span>
              {stats && (
                <span className="block text-xs text-zinc-500">
                  {t('admin.repos.stats', {
                    commits: stats.commit_count,
                    size: formatBytes(stats.storage_bytes),
                  })}
                </span>
              )}
            </button>
          )
        })}
      </nav>
      <div className="min-w-0 flex-1 overflow-auto">
        {card?.data ? (
          <RepoCard key={card.data.name} url={url} repo={card.data} isAdmin={isAdmin} />
        ) : card ? (
          <Loading error={card.error} />
        ) : (
          <p className="p-4 text-zinc-500">{t('admin.repos.choose')}</p>
        )}
      </div>
      {creating && (
        <CreateRepo
          url={url}
          onClose={() => setCreating(false)}
          onCreated={(name) => {
            setCreating(false)
            setChosen(name)
          }}
        />
      )}
    </div>
  )
}
