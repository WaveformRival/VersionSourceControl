import { useTranslation } from 'react-i18next'

import type { LocalState } from '../api/types'
import { statusMark } from '../changes/model'
import { cn } from '../lib/utils'

export function FileStatusIcon({ local }: { local: LocalState }) {
  const { t } = useTranslation()
  const mark = statusMark(local)
  return (
    <span
      title={mark ? t(`fileStatus.${mark.key}`) : undefined}
      className={cn('w-4 shrink-0 text-center font-bold', mark?.color)}
    >
      {mark?.letter}
    </span>
  )
}
