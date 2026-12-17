import { useTranslation } from 'react-i18next'

export function useDate() {
  const { i18n } = useTranslation()
  return (at: string) => new Date(at).toLocaleString(i18n.language)
}
