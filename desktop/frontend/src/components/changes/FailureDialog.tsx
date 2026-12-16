import { useTranslation } from 'react-i18next'

import type { FailureLine } from '../../changes/model'
import type { Failure } from '../../store/changes'
import { PathList } from '../ConfirmDialog'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'

/** An error that names files, with their list (05 §5). */
export function FailureDialog({
  failure,
  onRetry,
  onClose,
}: {
  failure: Failure
  /** «Получить и повторить» of OUT_OF_DATE. */
  onRetry: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const text = ({ path, owner, message }: FailureLine) => {
    if (owner) return `${path} — ${owner.name}${owner.host ? ` (${owner.host})` : ''}`
    return message ? `${path}: ${message}` : path
  }
  return (
    <Dialog title={failure.text} onClose={onClose}>
      <PathList lines={failure.lines.map(text)} />
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          {t('common.close')}
        </Button>
        {failure.code === 'OUT_OF_DATE' && (
          <Button onClick={onRetry}>{t('changes.receiveAndSend')}</Button>
        )}
      </div>
    </Dialog>
  )
}
