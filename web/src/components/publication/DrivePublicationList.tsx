import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../api/client'
import { downloadAssetId, destinationKey } from '../../lib/publication'
import { publicationsForTab } from '../../lib/drivePublications'
import { packKey, packThrottle, packsForTab } from '../../lib/drivePacks'
import { DrivePackCard } from './DrivePackCard'
import type { Tab } from '../downloads/tabs'
import { usePublication } from './PublicationContext'
import { DrivePublicationCard } from './DrivePublicationCard'
import type { DriveTabPublications } from './useDrivePublications'
import { usePublicationActions } from './usePublicationActions'

// The first page keeps the list light; the rest is reached with the "more"
// button. The files of a pack are not here: each pack is ONE card (with its
// own paged file list), however many files it has.
const MAX_SHOWN = 20
const PAGE = 50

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
  const { items, packs, reload } = drive
  const { busyId, error, cancel, toggleSeed, toggleArchive } = usePublicationActions(reload)
  const names = useMemo(() => new Map(downloads.map(d => [downloadAssetId(d), d.name])), [downloads])
  const seedable = useMemo(
    () => new Set((ctx?.destinations ?? []).filter(d => d.seedable === true).map(destinationKey)),
    [ctx?.destinations],
  )

  // Extra cards revealed with the "more" button; a tab change starts over.
  const [extra, setExtra] = useState({ tab: activeTab, count: 0 })
  const revealed = extra.tab === activeTab ? extra.count : 0
  const forTab = publicationsForTab(items, activeTab)
  const shown = forTab.slice(0, MAX_SHOWN + revealed)
  const hidden = forTab.length - shown.length
  const tabPacks = packsForTab(packs, activeTab)
  if (ctx === null || (shown.length === 0 && tabPacks.length === 0)) return null
  return (
    <div className="flex flex-col gap-4 mb-4">
      {error && <p role="alert" className="text-xs text-red-500">{error}</p>}
      {tabPacks.map(pack => (
        <DrivePackCard key={packKey(pack)} pack={pack} tab={activeTab}
          seedable={seedable.has(destinationKey({ accountId: pack.accountId, logicalId: pack.logicalId }))}
          throttle={packThrottle(pack)} onChanged={reload} />
      ))}
      {shown.map(p => (
        <DrivePublicationCard key={p.id} p={p}
          name={p.name || names.get(p.assetId) || p.assetId}
          seedable={seedable.has(destinationKey(p))}
          busy={busyId === p.id} onCancel={cancel} onSeed={toggleSeed} onArchive={toggleArchive} />
      ))}
      {hidden > 0 && (
        <button type="button" className="text-xs text-text-muted hover:text-text-primary text-center"
          onClick={() => setExtra({ tab: activeTab, count: revealed + PAGE })}>
          {t('publication.card.more', { count: hidden })}
        </button>
      )}
    </div>
  )
}
