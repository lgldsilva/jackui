import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  type PackFilter, type PackRef, type Publication, type PublicationPack,
} from '../../api/publication'
import { FilePager } from '../downloads/manager/FilePager'
import { usePackPage } from './usePackPage'
import { DrivePublicationCard } from './DrivePublicationCard'
import { usePublicationActions } from './usePublicationActions'
import './drivePackFiles.css'

export type PackTotals = Pick<PublicationPack, 'total' | 'running' | 'waiting' | 'verified' | 'failed' | 'cancelled'>

// packTotalFor mirrors packs.go's packFilters exactly: all = Total,
// active = Running+Waiting, failed = Failed+Cancelled (a cancelled file is a
// failed one), done = Verified.
export function packTotalFor(f: PackFilter, c: PackTotals): number {
  if (f === 'all') return c.total
  if (f === 'active') return c.running + c.waiting
  if (f === 'failed') return c.failed + c.cancelled
  return c.verified
}

const FILTERS: readonly PackFilter[] = ['all', 'active', 'failed', 'done']

export function DrivePackFiles({ pack, initialFilter, seedable, version, onChanged }: {
  readonly pack: PackRef & Pick<Publication, 'trackerDomains'> & PackTotals
  readonly initialFilter: PackFilter
  readonly seedable: boolean
  readonly version: string
  readonly onChanged: () => unknown
}) {
  const { t } = useTranslation()
  const [filter, setFilter] = useState(initialFilter)
  const total = packTotalFor(filter, pack)
  const { paging, items, load, failed } = usePackPage(pack, filter, total, version)
  const actions = usePublicationActions(() => { load(); onChanged() })

  return (
    <div className="dm-pack-files flex flex-col gap-3 pt-1">
      <div role="group" aria-label={t('publication.pack.filterLabel')} className="flex gap-1.5 flex-wrap">
        {FILTERS.map(f => (
          <button key={f} type="button" aria-pressed={f === filter}
            className={`text-[11px] px-2 py-0.5 rounded-md border ${f === filter ? 'border-cyan-500/60 text-text-primary' : 'border-strong/40 text-text-muted'}`}
            onClick={() => setFilter(f)}>
            {t(`publication.pack.filter.${f}`)}
          </button>
        ))}
      </div>
      {actions.error && <p role="alert" className="text-xs text-red-500">{actions.error}</p>}
      {failed && <p role="alert" className="text-xs text-red-500">
        {t('publication.pack.loadFailed')}{' '}
        <button type="button" className="underline font-medium" onClick={load}>{t('common.retry')}</button>
      </p>}
      {items?.length === 0 && <p className="text-xs text-text-muted">{t('publication.pack.noFiles')}</p>}
      <div className="dm-pack-files-list" key={filter + paging.page + '-' + paging.pageSize}>
        {items?.map(p => (
          <DrivePublicationCard key={p.id} packHash={pack.infoHash} p={{ ...p, trackerDomains: pack.trackerDomains }} name={p.name || p.assetId} seedable={seedable}
            busy={actions.busyId === p.id} onCancel={actions.cancel} onSeed={actions.toggleSeed} onArchive={actions.toggleArchive} />
        ))}
      </div>
      {/* Always reachable: the list scrolls above, the pager never does. */}
      <div className="dm-pack-files-pager">
        <FilePager total={total} {...paging} />
      </div>
    </div>
  )
}
