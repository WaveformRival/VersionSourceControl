import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { formatBytes } from '../lib/format'
import { useOps, type RunningOp } from '../store/ops'
import { Button } from './ui/button'

function Operation({ op }: { op: RunningOp }) {
  const { t } = useTranslation()
  const share = op.bytes_total > 0 ? Math.min(100, (op.bytes_done * 100) / op.bytes_total) : 0
  const cancel = () =>
    call('ops.cancel', { op_id: op.op_id }).catch((error: unknown) =>
      toast.error(errorText(t, toAgentError(error))),
    )
  return (
    <div className="space-y-1 p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium">
          {t(`ops.stage.${op.stage}`, { defaultValue: op.stage })}
        </span>
        <Button variant="ghost" size="sm" onClick={() => void cancel()}>
          {t('common.cancel')}
        </Button>
      </div>
      {op.message && <div className="truncate text-xs text-zinc-500">{op.message}</div>}
      <div className="h-1.5 rounded bg-zinc-200 dark:bg-zinc-800">
        <div className="h-full rounded bg-sky-600" style={{ width: `${share}%` }} />
      </div>
      <div className="flex justify-between text-xs text-zinc-500">
        <span>{t('ops.files', { done: op.files_done, count: op.files_total })}</span>
        <span>
          {formatBytes(op.bytes_done)} / {formatBytes(op.bytes_total)}
          {op.speed > 0 && ` · ${formatBytes(op.speed)}/s`}
        </span>
      </div>
    </div>
  )
}

export function OperationsPanel() {
  const { t } = useTranslation()
  const ops = Object.values(useOps((s) => s.ops))
  if (ops.length === 0) return null
  return (
    <section
      aria-label={t('ops.title')}
      className="fixed right-3 bottom-3 w-80 divide-y divide-zinc-200 rounded-lg border border-zinc-200 bg-white shadow-lg dark:divide-zinc-800 dark:border-zinc-800 dark:bg-zinc-900"
    >
      {ops.map((op) => (
        <Operation key={op.op_id} op={op} />
      ))}
    </section>
  )
}
