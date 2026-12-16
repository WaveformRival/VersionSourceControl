import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'

import en from './en.json'
import ru from './ru.json'

void i18n.use(initReactI18next).init({
  resources: { ru: { translation: ru }, en: { translation: en } },
  // The choice of the user comes with the settings; until then the system decides.
  lng: navigator.language.startsWith('ru') ? 'ru' : 'en',
  fallbackLng: 'ru',
  interpolation: { escapeValue: false }, // React escapes itself
})

export default i18n
