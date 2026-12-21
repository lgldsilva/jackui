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
import type { Content, Row } from './queue'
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

// Streams and whole torrents have one set of commands, even with many files.
function TorrentContents({ row }: Readonly<{ row: Row }>) {
  const { t } = useTranslation()
  const [offset, setOffset] = useState(0)
  const files = row.live?.files
  // Only CONFIRMED parents may list the live torrent's contents (stream
  // parents, joined whole-torrent locals): a Drive row without pack/pub/node
  // or a parentless local with a same-hash live would list files outside the
  // cut. File-scoped children (no WHOLE index) are excluded by the same gate.
  if (!files || files.length < 2 || row.nodes || !liveSwarmVisible(row)) return null
  const limit = 50
  const start = offset < files.length ? offset : 0
  const end = Math.min(start + limit, files.length)
  return <>
    {files.slice(start, end).map(f => <div key={f.index} className="dm-torrent-file">
      <span className="truncate" title={f.path}>{f.path}</span>
      <progress aria-label={f.path} value={f.progress} max={1} />
      <span>{formatBytes(f.size)}</span>
    </div>)}
    {files.length > limit && <div className="flex justify-between py-2">
      <button disabled={!start} onClick={() => setOffset(start - limit)}>{t('publication.pack.prev')}</button>
      {t('publication.pack.range', { from: start + 1, to: end })}
      <button disabled={end === files.length} onClick={() => setOffset(end)}>{t('publication.pack.next')}</button>
    </div>}
  </>
}

function Files({row:r, content:c}: Readonly<{row:Row; content:Content}>) {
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
    <TorrentContents row={r}/>
  </FileListContext.Provider>
}

// Lower-panel resize bounds, in px. The splitter is a native range input:
// arrows/PageUp/PageDown step the height, Home/End jump to the bounds and
// pointer drags are native — no custom handlers, accessible by default.
const MIN_DETAIL = 96
const maxDetail = () => Math.max(MIN_DETAIL, Math.round(window.innerHeight * 0.6))
const clampDetail = (h: number) => Math.min(maxDetail(), Math.max(MIN_DETAIL, h))

export function Details({ row, content, panel, open, close }: Readonly<{
  row: Row; content: Content; panel: Panel; open:(p:Panel)=>void; close:()=>void
}>) {
  const { t } = useTranslation()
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
  return <section ref={section} tabIndex={-1} className="dm-detail"
    style={detailHeight > 0 ? ({ '--dm-detail-h': `${detailHeight}px` } as CSSProperties) : undefined}>
    <input type="range" className="dm-resize" aria-label={t('manager.details')}
      min={MIN_DETAIL} max={maxDetail()} step={16}
      value={detailHeight > 0 ? detailHeight : Math.round(window.innerHeight * 0.3)}
      onChange={e => apply(Number(e.target.value))}/>
    <div className="dm-tabs">{panels.map(p =>
      <button key={p} aria-pressed={p===panel} onClick={() => open(p)}>{t(`manager.${p}`)}</button>)}
      <button className="ml-auto" aria-label={t('manager.close')} onClick={close}><X size={17}/></button>
    </div>
    <div className={panel === 'files' ? 'dm-detail-body dm-files' : 'dm-detail-body'}>
      {panel !== 'files' && <h3 className="font-semibold truncate">{row.name}</h3>}
      {panel === 'summary' && <Summary row={row}/>}
      {panel === 'peers' && <>
        {row.live && <TorrentConnections info={row.live}/>}
        {row.files.length > 0 && <PeersTab downloadId={row.files[0].id}/>}
        {!row.live && !row.files.length && t('downloads.page.swarmUnknown')}
      </>}
      {panel === 'trackers' && <TrackerTab hash={row.hash} fallbackHosts={Array.from(hosts) /* masked domains only */}/>}
      {panel === 'files' && <Files key={row.id} row={row} content={content}/>}
    </div>
  </section>
}
