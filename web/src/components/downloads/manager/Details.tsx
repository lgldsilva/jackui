import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { liveSwarmVisible } from './files'
import { useTranslation } from 'react-i18next'
import { FileListContext } from '../CardParts'
import { X } from 'lucide-react'
import { trackerHosts } from '../../../lib/trackerHosts'
import { formatBytes } from '../../../lib/format'
import { usePersistedState } from '../../../lib/storage'
import PeersTab from '../../downloadInspect/PeersTab'
import { TorrentConnections } from '../../TorrentConnections'
import { DownloadsTabContent } from '../DownloadsTabContent'
import { TrackerTab } from './TrackerTab'
import { FilesActions } from './FilesActions'
import { FilesTable } from './FilesTable'
import { PackFilesReadonly } from './PackFilesReadonly'
import { useKnownFiles, useParentFiles } from './useParentFiles'
import type { Content, Row, Scope } from './queue'
import { speed } from './ManagerTable'

export type Panel = 'summary' | 'peers' | 'trackers' | 'files'
export const panels: Panel[] = ['summary','peers','trackers','files']

function Summary({row:r}: Readonly<{row:Row}>) {
  const { t } = useTranslation()
  const rate = r.pack?.rateBps ?? r.pub?.rateBps
  const uploaded = r.live?.bytesUploaded ?? r.files[0]?.bytesUploaded
  return <div className="dm-summary">
    <div><b>{t(`manager.${r.state}`)}</b>
      <span>↓ {speed(r.down)} · ↑ {speed(r.up)}</span>
      {uploaded !== undefined && <span>{t('manager.session')} · {formatBytes(uploaded)}</span>}
    </div>
    <div>{r.nodes ? <>
      <span>Drive · {r.nodes.join(', ') || '—'} · {speed(rate)}</span>
      <span>{t('manager.seedNode')} · {r.seedNode || '—'}</span>
      {r.pack && <span>{r.pack.seeding}/{r.pack.total} {t('manager.seeding')}</span>}
    </> : <span>{r.files.length ? t('manager.primary') : 'Streaming'}</span>}
    {r.live?.activePeers !== undefined && <span>{r.live.seeders} seeds · {Math.max(0,r.live.activePeers-r.live.seeders)} leechers</span>}
    </div>
    {r.risk && <div className="dm-risk"><b>{t('downloads.page.hrSummary')}</b>
      <details><summary className="cursor-pointer">{t('downloads.page.hrUnknown')}</summary>{t('downloads.page.hrDetails')}</details></div>}
  </div>
}

// The files tab's PREVIOUS body (the full card view with the old per-file
// actions). It stays reachable from the compact list via the expandable
// <details> — the classic per-file controls are never lost. Drive packs keep
// this view DIRECTLY (DrivePackCard already paginates and acts per file; a
// compact list would duplicate the pack's rows).
function LegacyFiles({ row: r, content: c }: Readonly<{ row: Row; content: Content }>) {
  const tab = c.activeTab
  // Stream inference only for CONFIRMED parents (liveSwarmVisible), and
  // never for rows that already carry their own files — a whole-torrent
  // local row (-2) already gets the swarm via downloadSwarms: duplicating
  // it in tabTorrents would render the stream twice and double streamDrop.
  const stream = !r.files.length && liveSwarmVisible(r) && r.live ? [r.live] : []
  return <FileListContext.Provider value={r.pack ? 'pack' : 'single'}>
    <DownloadsTabContent {...c} onToggleSelected={undefined} hasCompletedForTab={false} effectiveCompletedFilter="all"
      downloadSwarms={r.files.length > 0 && r.live ? [r.live] : undefined}
      tabDownloads={{ ...c.tabDownloads, [tab]: r.files }}
      tabTorrents={{ ...c.tabTorrents, [tab]: stream }}
      drive={{ reload: c.drive.reload, items: r.pub ? [r.pub] : [], packs: r.pack ? [r.pack] : [] }}/>
  </FileListContext.Provider>
}

/** Compact list page size — offset paging over the FULL flattened list, so
 * no file is ever dropped between pages (unlike a first-page API cut). */
const COMPACT_LIMIT = 50

function Files({ row: r, content: c, scope, readonly, refresh, onKnownFiles }: Readonly<{
  row: Row; content: Content; scope?: Scope; readonly?: boolean; refresh?: () => Promise<void>
  onKnownFiles?: (parent: Row, names: string[]) => void
}>) {
  const { t } = useTranslation()
  const tab = c.activeTab
  // Guests and the archived tab are read-only even if the caller forgets.
  const ro = readonly === true || tab === 'archived'
  // One row per file of THIS parent only (flattenQueue([row]) — whole -2 and
  // streams expand via the live/parent-scoped metadata; a partial selection
  // never pulls in same-hash siblings). Rate/ETA per delta reuses rates.ts.
  const { rows, rates, paths } = useParentFiles(r, tab)
  const [selected, setSelected] = useState(() => new Set<string>())
  const [offset, setOffset] = useState(0)
  const [expanded, setExpanded] = useState(false)
  // Read-only (guest/archived): the legacy card view stays UNREACHABLE — no
  // summary, and info/context-click cannot expand it. Only the compact list.
  const openLegacy = ro ? () => {} : () => setExpanded(true)
  // Known-files notification: ONLY whole -2 and stream parents (a partial
  // selection never reports same-hash siblings; Drive is not a local list).
  const notifyParent = !!r.files.some(f => f.fileIndex === -2)
    || (!r.files.length && !r.pack && !r.pub && liveSwarmVisible(r))
  useKnownFiles({ row: r, rows, paths, enabled: notifyParent }, onKnownFiles)
  // Drive pack: EDITABLE sessions keep the pack card (its pagination, actions
  // AND heading). READ-ONLY sessions get the pack's REAL paginated files via
  // listPackPublications — no mutable actions anywhere.
  if (r.pack && ro) return <PackFilesReadonly pack={r.pack} name={r.pack.folder}/>
  if (r.pack) return <LegacyFiles row={r} content={c}/>
  const start = offset < rows.length ? offset : 0
  const pageRows = rows.slice(start, start + COMPACT_LIMIT)
  // Selection spans pages: resolved against ALL the parent's rows, deduped
  // by the operational parent inside FilesActions/planFileJobs.
  const chosen = rows.filter(x => selected.has(x.id))
  return <>
    <div className="dm-file-head">
      <h3 className="font-semibold truncate">{r.name}</h3>
      {scope && !ro && chosen.length > 0 && <div className="dm-file-actions">
        <FilesActions rows={chosen} scope={scope} content={c} disabled={false}
          refresh={refresh ?? (async () => {})}/>
      </div>}
    </div>
    <FilesTable rows={pageRows} rates={rates} selected={selected} select={setSelected}
      inspect={openLegacy} menu={openLegacy} disabled={ro} showParent={false}/>
    {rows.length > COMPACT_LIMIT && <div className="dm-pager">
      <button disabled={!start} onClick={() => setOffset(Math.max(0, start - COMPACT_LIMIT))}>{t('publication.pack.prev')}</button>
      <span>{t('publication.pack.range', { from: start + 1, to: Math.min(start + COMPACT_LIMIT, rows.length) })}</span>
      <button disabled={start + COMPACT_LIMIT >= rows.length} onClick={() => setOffset(start + COMPACT_LIMIT)}>{t('publication.pack.next')}</button>
    </div>}
    {!ro && <details className="dm-legacy-files" open={expanded} onToggle={e => setExpanded((e.target as HTMLDetailsElement).open)}>
      <summary>{t('manager.individualActions')}</summary>
      {/* Mounted ONLY while expanded — a collapsed render would keep every
          per-file action alive in the background. `open` is controlled so a
          user collapse syncs the state. */}
      {expanded && <LegacyFiles row={r} content={c}/>}
    </details>}
  </>
}

// Lower-panel resize bounds, in px. The splitter is a native range input:
// arrows/PageUp/PageDown step the height, Home/End jump to the bounds and
// pointer drags are native — no custom handlers, accessible by default.
const MIN_DETAIL = 96
const maxDetail = () => Math.max(MIN_DETAIL, Math.round(window.innerHeight * 0.6))
const clampDetail = (h: number) => Math.min(maxDetail(), Math.max(MIN_DETAIL, h))

export function Details({ row, content, scope, readonly, refresh, onKnownFiles, panel, open, close }: Readonly<{
  row: Row; content: Content; scope?: Scope; readonly?: boolean; refresh?: () => Promise<void>
  onKnownFiles?: (parent: Row, names: string[]) => void
  panel: Panel; open:(p:Panel)=>void; close:()=>void
}>) {
  const { t } = useTranslation()
  // 40dvh default ONLY for the compact files grid; the pack card, summary,
  // peers and trackers keep the queue's 30dvh.
  // Persisted panel height (0 = default 30dvh from CSS). Set as a CSS var so
  // the mobile full-details overlay (height:auto) ignores it cleanly; the
  // panel flex-shrinks if the available space is smaller than the value.
  const [detailHeight, setDetailHeight] = usePersistedState('downloads.detailHeight', 0)
  const apply = (h: number) => setDetailHeight(clampDetail(h))
  const section = useRef<HTMLElement>(null)
  // The full-details overlay is driven by a CONTAINER query on .dm-root
  // (≤930px), not by the window, so watch the real container width.
  const [overlay, setOverlay] = useState(false)
  useEffect(() => {
    const root = section.current?.closest('.dm-root') as HTMLElement | null
    if (!root || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => setOverlay(root.clientWidth <= 930))
    ro.observe(root)
    return () => ro.disconnect()
  }, [])
  // Overlay open: the panel takes focus and the covered bar/queue/footer are
  // inert (out of the tab order) while open; closing restores focus to the
  // element that opened the panel. Desktop never applies inert (overlay false).
  useEffect(() => {
    const el = section.current
    if (!el || !overlay) return
    const siblings = [...el.parentElement!.children].filter(c => c !== el)
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null
    siblings.forEach(c => c.setAttribute('inert', ''))
    el.focus({ preventScroll: true })
    return () => {
      siblings.forEach(c => c.removeAttribute('inert'))
      before?.focus({ preventScroll: true })
    }
  }, [overlay])
  const hosts = new Set([
    ...trackerHosts(row.live?.trackers), ...row.files.flatMap(f => trackerHosts([],f.magnet)),
    ...(row.pack?.trackerDomains ?? row.pub?.trackerDomains ?? []),
  ])
  const defaultFraction = panel === 'files' && (!row.pack || readonly) ? 0.4 : 0.3
  return <section ref={section} tabIndex={-1} className="dm-detail"
    style={detailHeight > 0 ? ({ '--dm-detail-h': `${detailHeight}px` } as CSSProperties) : undefined}>
    <input type="range" className="dm-resize" aria-label={t('manager.details')}
      min={MIN_DETAIL} max={maxDetail()} step={16}
      value={detailHeight > 0 ? detailHeight
        : Math.round(window.innerHeight * defaultFraction)}
      onChange={e => apply(Number(e.target.value))}/>
    <div className="dm-tabs">{panels.map(p =>
      <button key={p} aria-pressed={p===panel} onClick={() => open(p)}>{t(`manager.${p}`)}</button>)}
      <button className="ml-auto" aria-label={t('manager.close')} onClick={close}><X size={17}/></button>
    </div>
    <div className={panel === 'files' ? 'dm-detail-body dm-files' : 'dm-detail-body'}>
      {/* Files tab: the title lives in Files' own head row (same line as the
          actions); a Drive pack keeps ONLY the card's original heading. */}
      {panel !== 'files' && <h3 className="font-semibold truncate">{row.name}</h3>}
      {panel === 'summary' && <Summary row={row}/>}
      {panel === 'peers' && <>
        {row.live && <TorrentConnections info={row.live}/>}
        {row.files.length > 0 && <PeersTab downloadId={row.files[0].id}/>}
        {!row.live && !row.files.length && t('downloads.page.swarmUnknown')}
      </>}
      {panel === 'trackers' && <TrackerTab hash={row.hash} fallbackHosts={Array.from(hosts) /* masked domains only */}/>}
      {panel === 'files' && <Files key={row.id} row={row} content={content} scope={scope} readonly={readonly} refresh={refresh} onKnownFiles={onKnownFiles}/>}
    </div>
  </section>
}
