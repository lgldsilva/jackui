import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { listPackPublications, type PackFilter, type PackRef, type Publication } from '../../../api/publication'
import { driveRowFromPub, type FileRow } from './files'
import { FilesTable } from './FilesTable'
import type { Row } from './queue'

const PAGE = 50

/** Read-only pack file list (guests / archived tab): the pack's REAL paginated
 * publication intents via listPackPublications — scoped to the pack's
 * infoHash + account + logical destination, one bounded page per request with
 * ONE extra item to detect the next page (the DrivePackFiles contract).
 * Rows reuse files.ts driveRowFromPub: remote_verified shows COMPLETED (never
 * 0%) and rateBps shows as the file's real upload. NO mutable actions:
 * selection is disabled and the context/details button is inert. */
export function PackFilesReadonly({ pack, name }: Readonly<{ pack: PackRef; name: string }>) {
  const { t } = useTranslation()
  const [offset, setOffset] = useState(0)
  // null = loading: neither stale rows nor the empty message render mid-load.
  const [items, setItems] = useState<Publication[] | null>(null)
  const [error, setError] = useState(false)
  const { infoHash, accountId, logicalId } = pack // primitive deps: the pack object is rebuilt per poll
  const load = useCallback(() => {
    let cancelled = false
    setItems(null) // a page turn or pack switch never shows the previous page's rows
    listPackPublications({ infoHash, accountId, logicalId }, 'all' as PackFilter, offset, PAGE + 1)
      .then(list => { if (!cancelled) { setItems(list); setError(false) } })
      .catch(() => { if (!cancelled) setError(true) })
    return () => { cancelled = true }
  }, [infoHash, accountId, logicalId, offset])
  useEffect(() => load(), [load])
  const rows: (FileRow & Partial<Row>)[] = (items ?? []).slice(0, PAGE).map((p: Publication) => ({
    ...driveRowFromPub(p),
    id: 'drive:' + p.id,
    parentName: name, // the pack folder (panel scope), not the pub's own name
    accountId, logicalId,
  }))
  return <>
    <h3 className="font-semibold truncate">{name}</h3>
    {error && <p role="alert">{t('publication.pack.loadFailed')}</p>}
    {!error && items !== null && items.length === 0 && <p className="p-5 text-center">{t('publication.pack.noFiles')}</p>}
    {/* FilesTable only once the page has rows: its own empty state would
        duplicate the empty/failed messages above. */}
    {rows.length > 0 && <FilesTable rows={rows} selected={new Set<string>()} select={() => {}}
      inspect={() => {}} menu={() => {}} disabled showParent={false}/>}
    {(offset > 0 || (items?.length ?? 0) > PAGE) && <div className="dm-pager">
      <button disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>{t('publication.pack.prev')}</button>
      <span>{t('publication.pack.range', { from: offset + 1, to: offset + Math.min(PAGE, items?.length ?? 0) })}</span>
      <button disabled={(items?.length ?? 0) <= PAGE} onClick={() => setOffset(offset + PAGE)}>{t('publication.pack.next')}</button>
    </div>}
  </>
}
