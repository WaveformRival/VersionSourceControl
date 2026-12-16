import { useTranslation } from 'react-i18next'

import type { FileLock } from '../api/types'
import { cn } from '../lib/utils'

export function LockBadge({ lock, workspaceId }: { lock: FileLock; workspaceId: string }) {
  const { t } = useTranslation()
  let title = t('lock.other', { name: lock.owner_name, host: lock.host_name })
  if (lock.is_mine) {
    title =
      lock.workspace_id === workspaceId
        ? t('lock.mine')
        : t('lock.elsewhere', { host: lock.host_name })
  }
  return (
    <span
      title={title}
      className={cn('shrink-0 text-xs whitespace-nowrap', !lock.is_mine && 'text-red-600')}
    >
      🔒{!lock.is_mine && ` ${lock.owner_name}`}
    </span>
  )
}
