import { useTranslation } from 'react-i18next'
import { hashOfAsset } from '../../lib/drivePublications'
import type { trackerScope } from '../../lib/trackerScope'

// A swarm is shared between accounts. Only the tracker can attribute credit.
export function SeedRisk({ scope }: { readonly scope: ReturnType<typeof trackerScope> }) {
  const { t } = useTranslation()
  const names = new Map<string, string>()
  for (const d of scope.items) {
    if (scope.risk(d)) names.set(d.infoHash, d.name)
  }
  for (const p of scope.drive.packs) {
    if (scope.atRisk(p.infoHash)) names.set(p.infoHash, p.folder)
  }
  for (const p of scope.drive.items) {
    const hash = hashOfAsset(p.assetId)
    if (scope.atRisk(hash)) names.set(hash, p.name || hash.slice(0, 8))
  }
  if (!names.size) return null
  return <details className="rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-300">
    <summary className="cursor-pointer">{t('downloads.page.hrSummary')} ({names.size})</summary>
    <p className="mt-2">{t('downloads.page.hrWarning')}</p>
    <p className="mt-1">{t('downloads.page.hrDetails')}</p>
    <ul className="max-h-40 overflow-y-auto mt-2">
      {[...names].map(([hash, name]) => {
        return <li key={hash} className="flex items-center justify-between gap-3 py-1">
          <span className="truncate" title={name}>{name}</span>
          <span className="shrink-0 tabular-nums">{t('downloads.page.hrUnknown')}</span>
        </li>
      })}
    </ul>
  </details>
}
