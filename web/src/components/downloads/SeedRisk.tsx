import { useTranslation } from 'react-i18next'
import { hashOfAsset } from '../../lib/drivePublications'
import { useGoals, type GoalTarget } from '../../lib/seedGoals'
import { liveOnly, type trackerScope } from '../../lib/trackerScope'

export function SeedRisk({ scope }: { readonly scope: ReturnType<typeof trackerScope> }) {
  const { t } = useTranslation()
  const goals = useGoals()
  const rows = new Map<string, { name: string; text: string; risk: boolean }>()
  function add(target: GoalTarget, fallback: boolean) {
    const hash = target.infoHash.toLowerCase()
    const decision = goals?.decide(target) ?? { risk: fallback, text: fallback ? t('downloads.page.hrUnknown') : '' }
    if (!decision.text) return
    const key = `${goals?.viewer === undefined ? 0 : target.userId ?? goals.viewer}:${hash}`
    rows.set(key, { name: target.name || hash.slice(0, 8), ...decision })
  }
  goals?.known.forEach(infoHash => add({ infoHash }, false))
  liveOnly(scope.items, scope.torrents).forEach(s => add(s, scope.atRisk(s.infoHash)))
  scope.drive.items.forEach(p => {
    const infoHash = hashOfAsset(p.assetId)
    add({ infoHash, name: p.name }, scope.atRisk(infoHash))
  })
  scope.drive.packs.forEach(p => add({ infoHash: p.infoHash, name: p.folder }, scope.atRisk(p.infoHash)))
  scope.items.forEach(d => add(d, scope.risk(d)))
  if (!rows.size) return null
  return <details className="dm-held rounded-lg bg-surface-secondary px-3 py-2 text-xs text-text-primary">
    <summary className="cursor-pointer">{t('downloads.page.goalTitle')} ({rows.size})</summary>
    <p className="mt-2">{t('downloads.page.hrDetails')}</p>
    <ul className="max-h-40 overflow-y-auto mt-2">
      {[...rows].map(([key, row]) => <li key={key} className="flex flex-wrap justify-between gap-x-3 py-1">
        <span className="truncate" title={row.name}>{row.name}:</span>
        <span className={row.risk ? 'text-amber-800 dark:text-amber-300' : 'text-emerald-700 dark:text-emerald-300'}>{row.text}</span>
      </li>)}
    </ul>
  </details>
}
