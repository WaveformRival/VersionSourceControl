import type { ComponentProps, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../../api/errors'

export function Loading({ error }: { error: unknown }) {
  const { t } = useTranslation()
  return error ? (
    <p role="alert" className="p-4 text-red-600">
      {errorText(t, toAgentError(error))}
    </p>
  ) : (
    <p className="p-4 text-zinc-500">{t('common.loading')}</p>
  )
}

export function Check({ label, ...props }: ComponentProps<'input'> & { label: ReactNode }) {
  return (
    <label className="flex items-center gap-2 text-sm">
      <input type="checkbox" {...props} />
      {label}
    </label>
  )
}
