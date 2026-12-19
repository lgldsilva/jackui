import { useTranslation } from 'react-i18next'

// Keep in sync with downloads.ListMaxResults in internal/downloads/store_list.go.
const DOWNLOAD_LIST_LIMIT = 5000

type Props = { readonly selected: number; readonly total: number }

// Both pickers keep only resolved file indices. Selecting every file instead
// queues one whole-torrent row, even for a pack larger than the list limit.
export function LargeSubsetWarning({ selected, total }: Props) {
  const { t } = useTranslation()
  if (selected <= DOWNLOAD_LIST_LIMIT || selected >= total) return null
  return (
    <output className="block mb-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-sm text-amber-900 dark:text-amber-200">
      {t('files.large_subset', { limit: DOWNLOAD_LIST_LIMIT, all: t('files.all') })}
    </output>
  )
}
