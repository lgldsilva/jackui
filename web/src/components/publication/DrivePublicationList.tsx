import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../api/client'
import { downloadAssetId, destinationKey } from '../../lib/publication'
import { publicationsForTab } from '../../lib/drivePublications'
import type { Tab } from '../downloads/tabs'
import { usePublication } from './PublicationContext'
import { DrivePublicationCard } from './DrivePublicationCard'
import type { DriveTabPublications } from './useDrivePublications'
import { usePublicationActions } from './usePublicationActions'

// Enough for the recent ones; older publications stay reachable on Drive.
const MAX_SHOWN = 20

// DrivePublicationList renders the user's Drive publications (loaded by the
// page) as cards inside the Downloads list, filtered by the active tab.
// Nothing when the feature is off or no publication belongs to the tab.
export function DrivePublicationList({ activeTab, downloads, drive }: {
  readonly activeTab: Tab
  readonly downloads: readonly DownloadEntry[]
  readonly drive: DriveTabPublications
}) {
  const { t } = useTranslation()
  const ctx = usePublication()
  const { items, reload } = drive
  const { busyId, error, cancel, toggleSeed, toggleArchive } = usePublicationActions(reload)
  const names = useMemo(() => new Map(downloads.map(d => [downloadAssetId(d), d.name])), [downloads])
  const seedable = useMemo(
    () => new Set((ctx?.destinations ?? []).filter(d => d.seedable === true).map(destinationKey)),
    [ctx?.destinations],
  )

  const forTab = publicationsForTab(items, activeTab)
  const shown = forTab.slice(0, MAX_SHOWN)
  const hidden = forTab.length - shown.length
  if (ctx === null || shown.length === 0) return null
  return (
    <div className="flex flex-col gap-4 mb-4">
      {error && <p role="alert" className="text-xs text-red-500">{error}</p>}
      {shown.map(p => (
        <DrivePublicationCard key={p.id} p={p}
          name={p.name || names.get(p.assetId) || p.assetId}
          seedable={seedable.has(destinationKey(p))}
          busy={busyId === p.id} onCancel={cancel} onSeed={toggleSeed} onArchive={toggleArchive} />
      ))}
      {hidden > 0 && <p className="text-xs text-text-muted text-center">{t('publication.card.more', { count: hidden })}</p>}
    </div>
  )
}
