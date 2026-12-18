import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { listPackPublications, type PackFilter, type PackRef, type Publication } from '../../api/publication'
import { useMountedRef } from '../../lib/useMountedRef'
import { DrivePublicationCard } from './DrivePublicationCard'
import { usePublicationActions } from './usePublicationActions'

export const PACK_PAGE = 50
const FILTERS: readonly PackFilter[] = ['all', 'active', 'failed', 'done']

// DrivePackFiles lists a pack's files page by page (the server sorts them by
// what needs attention), each with the single-publication card and actions.
// `version` changes whenever the pack summary was reloaded, so the shown
// pages follow it.
export function DrivePackFiles({ pack, initialFilter, seedable, version, onChanged }: {
  readonly pack: PackRef & Pick<Publication, 'trackerDomains'>
  readonly initialFilter: PackFilter
  readonly seedable: boolean
  readonly version: string
  readonly onChanged: () => unknown
}) {
  const { t } = useTranslation()
  const [filter, setFilter] = useState(initialFilter)
  const [offset, setOffset] = useState(0)
  const [items, setItems] = useState<Publication[] | null>(null)
  const [error, setError] = useState(false)
  const mounted = useMountedRef()
  const { infoHash, accountId, logicalId } = pack

  const load = useCallback(() => {
    // One file past the page tells whether a next page exists.
    listPackPublications({ infoHash, accountId, logicalId }, filter, offset, PACK_PAGE + 1)
      .then(list => { if (mounted.current) { setItems(list); setError(false) } })
      .catch(() => { if (mounted.current) setError(true) })
  }, [infoHash, accountId, logicalId, filter, offset, mounted])

  useEffect(() => { load() }, [load, version])
  const actions = usePublicationActions(() => { load(); onChanged() })

  return (
    <div className="flex flex-col gap-3 pt-1">
      <div role="group" aria-label={t('publication.pack.filterLabel')} className="flex gap-1.5 flex-wrap">
        {FILTERS.map(f => (
          <button key={f} type="button" aria-pressed={f === filter}
            className={`text-[11px] px-2 py-0.5 rounded-md border ${f === filter ? 'border-cyan-500/60 text-text-primary' : 'border-strong/40 text-text-muted'}`}
            onClick={() => { setFilter(f); setOffset(0) }}>
            {t(`publication.pack.filter.${f}`)}
          </button>
        ))}
      </div>
      {actions.error && <p role="alert" className="text-xs text-red-500">{actions.error}</p>}
      {error && <p role="alert" className="text-xs text-red-500">{t('publication.pack.loadFailed')}</p>}
      {items?.length === 0 && <p className="text-xs text-text-muted">{t('publication.pack.noFiles')}</p>}
      {items?.slice(0, PACK_PAGE).map(p => (
        <DrivePublicationCard key={p.id} p={{ ...p, trackerDomains: pack.trackerDomains }} name={p.name || p.assetId} seedable={seedable}
          busy={actions.busyId === p.id} onCancel={actions.cancel} onSeed={actions.toggleSeed} onArchive={actions.toggleArchive} />
      ))}
      {(offset > 0 || (items?.length ?? 0) > PACK_PAGE) && (
        <div className="flex items-center justify-between text-xs text-text-muted">
          <button type="button" disabled={offset === 0} className="hover:text-text-primary disabled:opacity-40"
            onClick={() => setOffset(Math.max(0, offset - PACK_PAGE))}>
            {t('publication.pack.prev')}
          </button>
          <span>{t('publication.pack.range', { from: offset + 1, to: offset + Math.min(PACK_PAGE, items?.length ?? 0) })}</span>
          <button type="button" disabled={(items?.length ?? 0) <= PACK_PAGE} className="hover:text-text-primary disabled:opacity-40"
            onClick={() => setOffset(offset + PACK_PAGE)}>
            {t('publication.pack.next')}
          </button>
        </div>
      )}
    </div>
  )
}
