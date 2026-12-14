import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'

// Guarded so the module can be imported outside the browser (e.g. Vitest's node
// env, where pure-function tests transitively import components that import this).
const savedLang = typeof localStorage === 'undefined' ? null : localStorage.getItem('jackui_language')
const browserLang = typeof navigator === 'undefined' ? '' : navigator.language
const defaultLang = savedLang || (browserLang.startsWith('en') ? 'en-US' : 'pt-BR')

const localeLoaders: Record<string, () => Promise<{ default: Record<string, unknown> }>> = {
  'pt-BR': () => import('../locales/pt.json'),
  'en-US': () => import('../locales/en.json'),
}

const lazyLocaleBackend = {
  type: 'backend' as const,
  init() {},
  read(language: string, _namespace: string, callback: (err: Error | null, data?: Record<string, unknown>) => void) {
    const loader = localeLoaders[language] ?? localeLoaders['pt-BR']
    loader()
      .then((mod) => callback(null, mod.default))
      .catch((err: unknown) => callback(err instanceof Error ? err : new Error(String(err))))
  },
}

// Resolves once the active locale chunk is loaded. main.tsx and test-setup.ts
// await this before mounting so the initial render never flashes raw keys while
// keeping the inactive locale out of the critical-path bundle (~85 KB saved).
export const i18nReady = i18n
  .use(lazyLocaleBackend)
  .use(initReactI18next)
  .init({
    lng: defaultLang,
    fallbackLng: false,
    supportedLngs: ['pt-BR', 'en-US'],
    load: 'currentOnly',
    interpolation: {
      escapeValue: false,
    },
  })

function updateDocumentLanguage(language: string) {
  if (typeof document !== 'undefined') document.documentElement.lang = language
}
i18n.on('languageChanged', updateDocumentLanguage)
void i18nReady.then(() => updateDocumentLanguage(i18n.language))

export default i18n
