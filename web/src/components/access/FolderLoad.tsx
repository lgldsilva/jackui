import { useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

export const fieldClass = 'w-full min-w-0 min-h-[44px] rounded-lg border border-default bg-surface px-3 text-sm'

// Call with a stable loader and key by account or directory. Old responses
// must never replace a different recipient's list or a newer folder view.
export function FolderLoad<T>({ load, children }: Readonly<{
  load: () => Promise<T>
  children: (data: T, reload: () => void) => ReactNode
}>) {
  const { t } = useTranslation()
  const [attempt, setAttempt] = useState(0)
  const [result, setResult] = useState<{ data: T } | 'error'>()
  const reload = () => {
    setResult(undefined)
    setAttempt(n => n + 1)
  }
  useEffect(() => {
    let current = true
    load().then(data => { if (current) setResult({ data }) })
      .catch(() => { if (current) setResult('error') })
    return () => { current = false }
  }, [attempt, load])

  if (!result) return <p role="status">{t('folders.loading')}</p>
  if (result === 'error') return (
    <div role="alert" className="text-sm text-red-400">
      {t('folders.load_failed')}
      <button type="button" className="min-h-[44px] px-3 underline" onClick={reload}>{t('folders.retry')}</button>
    </div>
  )
  return children(result.data, reload)
}
