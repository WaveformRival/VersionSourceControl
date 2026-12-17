import { useTranslation } from 'react-i18next'

import type { FailureLine } from '../../changes/model'
import type { Failure } from '../../store/changes'
import { PathList } from '../ConfirmDialog'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'

/** An error that names files, with their list (05 §5, §6). */
export function FailureDialog({ failure, onClose }: { failure: Failure; onClose: () => void }) {
  const { t } = useTranslation()
  const text = ({ path, owner, message }: FailureLine) => {
    if (owner) return `${path} — ${owner.name}${owner.host ? ` (${owner.host})` : ''}`
    return message ? `${path}: ${message}` : path
  }
  return (
    <Dialog title={failure.text} onClose={onClose}>
      {failure.note && <p className="text-sm">{failure.note}</p>}
      {failure.lines.length > 0 && <PathList lines={failure.lines.map(text)} />}
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          {t('common.close')}
        </Button>
        {failure.retry && <Button onClick={failure.retry}>{t('changes.receiveAndSend')}</Button>}
        {failure.forget && <Button onClick={failure.forget}>{t('changes.forget')}</Button>}
      </div>
    </Dialog>
  )
}
