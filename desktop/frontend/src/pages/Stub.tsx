import { useTranslation } from 'react-i18next'

/** A section that a later task builds. */
export function Stub({ title }: { title?: string }) {
  const { t } = useTranslation()
  return (
    <div className="p-6">
      {title && <h1 className="mb-2 text-lg font-semibold">{title}</h1>}
      <p className="text-zinc-500">{t('common.later')}</p>
    </div>
  )
}
