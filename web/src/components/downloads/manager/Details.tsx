import { useTranslation } from 'react-i18next'
import { X } from 'lucide-react'
import { trackerHosts } from '../../../lib/trackerHosts'
import { formatBytes } from '../../../lib/format'
import PeersTab from '../../downloadInspect/PeersTab'
import { TorrentConnections } from '../../TorrentConnections'
import { DownloadsTabContent } from '../DownloadsTabContent'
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

function Files({row:r, content:c}: Readonly<{row:Row; content:Content}>) {
  const tab = c.activeTab
  const stream = !r.files.length && !r.nodes && r.live ? [r.live] : []
  return <DownloadsTabContent {...c} onToggleSelected={undefined} hasCompletedForTab={false} effectiveCompletedFilter="all"
    downloadSwarms={r.files.length > 0 && r.live ? [r.live] : undefined}
    tabDownloads={{ ...c.tabDownloads, [tab]: r.files }}
    tabTorrents={{ ...c.tabTorrents, [tab]: stream }}
    drive={{ reload: c.drive.reload, items: r.pub ? [r.pub] : [], packs: r.pack ? [r.pack] : [] }}/>
}

export function Details({ row, content, panel, open, close }: Readonly<{
  row: Row; content: Content; panel: Panel; open:(p:Panel)=>void; close:()=>void
}>) {
  const { t } = useTranslation()
  const hosts = new Set([
    ...trackerHosts(row.live?.trackers), ...row.files.flatMap(f => trackerHosts([],f.magnet)),
    ...(row.pack?.trackerDomains ?? row.pub?.trackerDomains ?? []),
  ])
  return <section className="dm-detail">
    <div className="dm-tabs">{panels.map(p =>
      <button key={p} aria-pressed={p===panel} onClick={() => open(p)}>{t(`manager.${p}`)}</button>)}
      <button className="ml-auto" aria-label={t('manager.close')} onClick={close}><X size={17}/></button>
    </div>
    <div className="dm-detail-body">
      {panel !== 'files' && <h3 className="font-semibold truncate">{row.name}</h3>}
      {panel === 'summary' && <Summary row={row}/>}
      {panel === 'peers' && <>
        {row.live && <TorrentConnections info={row.live}/>}
        {row.files.length > 0 && <PeersTab downloadId={row.files[0].id}/>}
        {!row.live && !row.files.length && t('downloads.page.swarmUnknown')}
      </>}
      {panel === 'trackers' && <p className="break-all">{[...hosts].join(' · ') || '—'}</p>}
      {panel === 'files' && <Files row={row} content={content}/>}
    </div>
  </section>
}
