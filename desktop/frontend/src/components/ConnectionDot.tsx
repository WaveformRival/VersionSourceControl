import { useTranslation } from 'react-i18next'

import type { Connection } from '../api/types'
import { cn } from '../lib/utils'

const colors: Record<Connection, string> = {
  online: 'bg-emerald-500',
  offline: 'bg-zinc-400',
  auth_required: 'bg-amber-400',
  cert_untrusted: 'bg-amber-400',
  cert_changed: 'bg-amber-400',
  no_access: 'bg-red-500',
}

export function ConnectionDot({ state }: { state: Connection }) {
  const { t } = useTranslation()
  return (
    <span
      className={cn('size-2 shrink-0 rounded-full', colors[state])}
      title={t(`connection.${state}`)}
    />
  )
}
