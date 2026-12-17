// «Сервер» of the administration (05 §12): status, jobs and the audit log.
import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { useAdminAction, useAdminData } from '../../admin/hooks'
import { diskLow, formatUptime } from '../../admin/model'
import { serverCall } from '../../api/agent'
import { keys } from '../../api/keys'
import type { AdminStatus, AuditResponse, Job, JobKind } from '../../api/types'
import { formatBytes } from '../../lib/format'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'
import { VirtualList } from '../VirtualList'
import { Loading } from './common'
import { useDate } from './date'

function Status({ status: s }: { status: AdminStatus }) {
  const { t } = useTranslation()
  const facts: [string, string][] = [
    [t('admin.status.version'), s.version],
    [t('admin.status.uptime'), t('admin.status.uptimeValue', formatUptime(s.uptime_sec))],
    [t('admin.status.database'), formatBytes(s.db_size_bytes)],
    [t('admin.status.objects'), formatBytes(s.objects_bytes)],
    [t('admin.status.users'), String(s.users)],
  ]
  return (
    <>
      <dl className="grid grid-cols-[12rem_1fr] gap-x-4 text-sm">
        {facts.map(([name, value]) => (
          <div key={name} className="contents">
            <dt className="text-zinc-500">{name}</dt>
            <dd>{value}</dd>
          </div>
        ))}
        <dt className="text-zinc-500">{t('admin.status.disk')}</dt>
        <dd className={cn(diskLow(s) && 'font-semibold text-red-600')}>
          {t('admin.status.diskValue', {
            free: formatBytes(s.disk_free_bytes),
            total: formatBytes(s.disk_total_bytes),
          })}
        </dd>
      </dl>
      <table className="w-full max-w-xl text-sm">
        <thead className="text-left text-xs text-zinc-500">
          <tr>
            <th>{t('admin.status.repo')}</th>
            <th>{t('admin.status.commits')}</th>
            <th>{t('admin.status.size')}</th>
            <th>{t('admin.status.locks')}</th>
          </tr>
        </thead>
        <tbody>
          {s.repos.map((r) => (
            <tr key={r.name}>
              <td>{r.name}</td>
              <td>{r.commit_count}</td>
              <td>{formatBytes(r.storage_bytes)}</td>
              <td>{r.locks}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  )
}

function Jobs({ url, backup }: { url: string; backup: boolean }) {
  const { t } = useTranslation()
  const date = useDate()
  const action = useAdminAction(url)
  // A job ends by itself, so the list is polled.
  const jobs = useAdminData<{ jobs: Job[] }>(url, ['jobs'], '/api/v1/admin/jobs', 2000)
  const running = jobs.data?.jobs.some((j) => j.status === 'running') ?? false
  const kinds: JobKind[] = backup ? ['gc', 'fsck', 'backup'] : ['gc', 'fsck']
  return (
    <>
      <h3 className="font-semibold">{t('admin.status.jobs')}</h3>
      <div className="flex gap-2">
        {kinds.map((kind) => (
          <Button
            key={kind}
            size="sm"
            variant="outline"
            disabled={running || action.isPending}
            onClick={() =>
              action.mutate({ method: 'POST', path: '/api/v1/admin/jobs', body: { kind } })
            }
          >
            {t(`admin.jobs.${kind}`)}
          </Button>
        ))}
      </div>
      {!jobs.data ? (
        <Loading error={jobs.error} />
      ) : (
        <table className="w-full text-sm">
          <tbody>
            {jobs.data.jobs.map((j) => (
              <tr key={j.id} className="align-top">
                <td className="pr-3 whitespace-nowrap">{t(`admin.jobs.${j.kind}`)}</td>
                <td className={cn('pr-3', j.status === 'failed' && 'text-red-600')}>
                  {t(`admin.jobStatus.${j.status}`)}
                </td>
                <td className="pr-3 text-xs whitespace-nowrap">{date(j.started_at)}</td>
                <td className="pr-3 text-xs">{j.started_by?.login}</td>
                <td className="font-mono text-xs break-all">
                  {j.status !== 'running' && JSON.stringify(j.result)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </>
  )
}

function Audit({ url }: { url: string }) {
  const { t } = useTranslation()
  const date = useDate()
  const audit = useInfiniteQuery({
    queryKey: keys.admin(url, 'audit'),
    queryFn: ({ pageParam }) =>
      serverCall<AuditResponse>(
        url,
        'GET',
        '/api/v1/admin/audit',
        undefined,
        pageParam === undefined ? undefined : { before: String(pageParam) },
      ),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before ?? undefined,
  })
  const entries = audit.data?.pages.flatMap((p) => p.entries) ?? []
  return (
    <>
      <h3 className="font-semibold">{t('admin.status.audit')}</h3>
      {!audit.data ? (
        <Loading error={audit.error} />
      ) : (
        <div className="flex h-80 flex-col border border-zinc-200 dark:border-zinc-800">
          <VirtualList
            count={entries.length}
            rowHeight={24}
            keyOf={(i) => entries[i]!.id}
            onEnd={() => {
              if (audit.hasNextPage && !audit.isFetchingNextPage) void audit.fetchNextPage()
            }}
          >
            {(i) => {
              const e = entries[i]!
              const details = JSON.stringify(e.details)
              const what = details === '{}' ? e.target : `${e.target} ${details}`
              return (
                <div className="grid grid-cols-[10rem_6rem_11rem_1fr] gap-2 px-2 text-xs">
                  <span className="truncate">{date(e.created_at)}</span>
                  <span className="truncate">{e.user?.login}</span>
                  <span className="truncate">{e.action}</span>
                  <span className="truncate" title={`${what} ${e.ip}`}>
                    {what}
                  </span>
                </div>
              )
            }}
          </VirtualList>
        </div>
      )}
    </>
  )
}

export function Server({ url }: { url: string }) {
  const status = useAdminData<AdminStatus>(url, ['status'], '/api/v1/admin/status', 10_000)
  return (
    <div className="min-h-0 flex-1 space-y-4 overflow-auto p-4">
      {status.data ? <Status status={status.data} /> : <Loading error={status.error} />}
      <Jobs url={url} backup={status.data?.backup_enabled ?? false} />
      <Audit url={url} />
    </div>
  )
}
