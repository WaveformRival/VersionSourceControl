import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from './ui/button'
import { Dialog } from './ui/dialog'

/** The first paths of a list, and how many more there are. */
export function PathList({ lines }: { lines: string[] }) {
  const { t } = useTranslation()
  const shown = 100
  return (
    <ul className="max-h-60 overflow-auto font-mono text-xs break-all">
      {lines.slice(0, shown).map((line) => (
        <li key={line}>{line}</li>
      ))}
      {lines.length > shown && <li>{t('common.more', { count: lines.length - shown })}</li>}
    </ul>
  )
}

export function ConfirmDialog({
  title,
  description,
  confirm,
  onConfirm,
  onClose,
  children,
}: {
  title: string
  description: string
  confirm: string
  onConfirm: () => void
  onClose: () => void
  children?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <Dialog title={title} description={description} danger onClose={onClose}>
      {children}
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          {t('common.cancel')}
        </Button>
        <Button
          onClick={() => {
            onConfirm()
            onClose()
          }}
        >
          {confirm}
        </Button>
      </div>
    </Dialog>
  )
}
