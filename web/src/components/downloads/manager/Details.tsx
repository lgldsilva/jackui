import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { useTranslation } from 'react-i18next'
import { X } from 'lucide-react'
import { useGoals } from '../../../lib/seedGoals'
import { liveTrackerHosts, trackerHosts } from '../../../lib/trackerHosts'
import { formatBytes } from '../../../lib/format'
import { usePersistedState } from '../../../lib/storage'
import PeersTab from '../../downloadInspect/PeersTab'
import { TorrentConnections } from '../../TorrentConnections'
import { DownloadErrorBanner } from '../DownloadErrorBanner'
import { General } from './General'
import { TrackerTab } from './TrackerTab'
import { Files } from './tree/Files'
import type { Content, Row, Scope } from './queue'
import { speed } from './columns'
import { seedReasonText } from '../../../lib/seedReason'
import { seedProblemOf, stateOf, states } from './states'
import './general.css'

export type Panel = 'summary' | 'peers' | 'trackers' | 'files'
export const panels: Panel[] = ['summary','peers','trackers','files']

function Summary({row:r}: Readonly<{row:Row}>) {
  const { t } = useTranslation()
  const goals = useGoals()
  const goal = r.files.length ? goals?.group(r.files) : goals?.decide({ infoHash: r.hash, stream: !r.nodes })
  const rate = r.pack?.rateBps ?? r.pub?.rateBps
  const problem = seedProblemOf(r)
  const uploaded = r.live?.bytesUploaded ?? r.files[0]?.bytesUploaded
  return <div className="dm-summary">
    <div><b>{t(states[stateOf(r)].label)}</b>
      <span>↓ {speed(r.down)} · ↑ {speed(r.up)}</span>
      {uploaded !== undefined && <span>{t('manager.session')} · {formatBytes(uploaded)}</span>}
    </div>
    <div>{r.nodes ? <>
      <span>Drive · {r.nodes.join(', ') || '—'} · {speed(rate)}</span>
      <span>{t('manager.seedNode')} · {r.seedNode || '—'}</span>
      {r.pack && !problem && <span>{r.pack.seeding}/{r.pack.total} {t('manager.seeding')}</span>}
    </> : <span>{r.files.length ? t('manager.primary') : 'Streaming'}</span>}
    {r.live?.activePeers !== undefined && <span>{r.live.seeders} seeds · {Math.max(0,r.live.activePeers-r.live.seeders)} leechers</span>}
    </div>
    {problem && <div className="dm-risk" role="status"><b>{t('publication.seed.notSeeding', { reason: seedReasonText(t, problem) })}</b></div>}
    <DownloadErrorBanner files={r.files}/>
    {goal?.text && <div className={goal.risk ? 'dm-risk' : ''}>{goal.text}</div>}
  </div>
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
  const own = [
    ...row.files.flatMap(f => trackerHosts([],f.magnet)),
    ...(row.pack?.trackerDomains ?? row.pub?.trackerDomains ?? []),
  ]
  const hosts = new Set([...own, ...liveTrackerHosts(row.live?.trackers, own)])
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
      {panel === 'summary' && <><Summary row={row}/>{row.files.length > 0 && <General row={row}/>}</>}
      {panel === 'peers' && <>
        {row.live && <TorrentConnections info={row.live}/>}
        {row.files.length > 0 && <PeersTab downloadId={row.files[0].id}/>}
        {!row.live && !row.files.length && t('downloads.page.swarmUnknown')}
      </>}
      {panel === 'trackers' && <TrackerTab hash={row.hash} fallbackHosts={Array.from(hosts) /* masked domains only */}/>}
      {panel === 'files' && <Files key={row.id} row={row} content={content} scope={scope} readonly={readonly || content.activeTab === 'archived'} refresh={refresh} onKnownFiles={onKnownFiles}/>}
    </div>
  </section>
}
