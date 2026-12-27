import { useGoals } from '../../lib/seedGoals'
import { DriveTorrentDetails } from './DriveTorrentDetails'
import { amigos } from '../../lib/trackerScope'
import axios from 'axios'
import { useContext, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronRight, Clock, FolderOpen, Loader2, Play, Radio, Square, Server, X } from 'lucide-react'
import { cancelPack, resumePack, setPackSeed, type PublicationPack } from '../../api/publication'
import { packActive, packFilterFor, packPercent, packTab, type PackThrottle } from '../../lib/drivePacks'
import type { Tab } from '../downloads/tabs'
import { formatBytes } from '../../lib/format'
import { errMessage } from '../../lib/errMessage'
import { batchReason } from '../../lib/driveDirect'

// serverText is the server's own error text when it sent one.
function serverText(e: unknown): string {
  const data: unknown = axios.isAxiosError(e) ? e.response?.data : undefined
  const msg = typeof data === 'object' && data !== null ? (data as { error?: unknown }).error : undefined
  return typeof msg === 'string' ? msg : errMessage(e)
}
import { ActionButton } from '../downloads/ActionButton'
import { packSeedProblem, seedReasonText } from '../../lib/seedReason'
import { DriveBadge, Notice, uploadEta, SeedLocation } from './DrivePublicationCard'
import { CardProgress, CardShell, FileListContext, RateChips, type CardTone } from '../downloads/CardParts'
import { DrivePackFiles } from './DrivePackFiles'

// packTone is the card tone a download in the same state would have.
function packTone(p: PublicationPack): CardTone {
  const tab = packTab(p)
  if (tab === 'completed') return 'completed'
  if (tab === 'failed') return 'failed'
  if (tab === 'archived') return 'paused'
  return 'active'
}

// packDoneBytes is what already reached Drive plus what uploads now.
function packDoneBytes(p: PublicationPack): number {
  return Math.min(p.totalBytes, p.verifiedBytes + (p.progressBytes ?? 0))
}

type PackAction = 'cancel' | 'resume' | 'seedAll' | 'stopAll'

// usePackAction runs one pack-wide action at a time and keeps its error.
function usePackAction(pack: PublicationPack, onChanged: () => unknown) {
  const { t } = useTranslation()
  const [busy, setBusy] = useState<PackAction | null>(null)
  const [error, setError] = useState('')
  const goals = useGoals()
  const run = async (action: PackAction) => {
    if (action === 'stopAll' || action === 'cancel') {
      const risk = pack.trackerDomains?.some(amigos)
      const target = { infoHash: pack.infoHash, name: pack.folder, risk }
      let warning: string | null
      if (goals) warning = await goals.warning([target])
      else warning = risk ? t('downloads.page.hrWarning') : ''
      if (warning === null || (warning && !window.confirm(warning))) return
    }
    setBusy(action)
    setError('')
    const call = {
      cancel: cancelPack, resume: resumePack,
      seedAll: () => setPackSeed(pack, true), stopAll: () => setPackSeed(pack, false),
    }[action](pack)
    call
      // Files already created on Drive (being verified) cannot be cancelled:
      // say so instead of nothing happening.
      .then(n => { if (n === 0 && (action === 'cancel' || action === 'resume')) setError(t(`publication.pack.nothingTo.${action}`)) })
      .catch(e => setError(t(`publication.pack.${action}Failed`, { reason: batchReason(t, serverText(e)) })))
      .finally(() => { goals?.invalidate(); setBusy(null); onChanged() })
  }
  return { busy, error, run }
}

function Counts({ pack }: { readonly pack: PublicationPack }) {
  const { t } = useTranslation()
  const parts = [
    t('publication.pack.verified', { count: pack.verified, total: pack.total }),
    pack.running > 0 && t('publication.pack.running', { count: pack.running }),
    pack.waiting > 0 && t('publication.pack.waiting', { count: pack.waiting }),
    pack.failed > 0 && t('publication.pack.failed', { count: pack.failed }),
    pack.cancelled > 0 && t('publication.pack.cancelled', { count: pack.cancelled }),
    pack.seedRequested > 0 && t('publication.pack.requested', { count: pack.seedRequested }),
    (pack.seedErrors ?? 0) > 0 && t('publication.pack.seedBlocked', { count: pack.seedErrors }),
    pack.seeding > 0 && t('publication.pack.seeding', { count: pack.seeding }),
  ].filter(Boolean)
  return <p className="text-xs text-text-muted">{parts.join(' · ')}</p>
}

const throttleKeys = { rate: 'publication.pack.rateLimited', quota: 'publication.pack.quota', full: 'publication.pack.full' } as const

function ThrottleNotice({ throttle }: { readonly throttle: PackThrottle }) {
  const { t } = useTranslation()
  const until = new Date(throttle.until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return (
    <div role="status" className="flex items-start gap-2 text-xs text-amber-700 dark:text-amber-300 bg-amber-500/10 border border-amber-500/20 rounded-lg px-3 py-2">
      <Clock className="w-3.5 h-3.5 flex-shrink-0 mt-0.5" />
      <span>{t(throttleKeys[throttle.kind], { node: throttle.node, until })}</span>
    </div>
  )
}

// DrivePackCard stands for every file of one torrent sent to one Drive
// destination: counts by state, bytes on Drive, the nodes running it, a
// notice while Drive throttles them, cancel/resume for the whole pack, and
// the files page by page on demand.
export function DrivePackCard({ pack, tab, seedable, throttle, onChanged }: {
  readonly pack: PublicationPack
  readonly tab: Tab
  readonly seedable: boolean
  readonly throttle: PackThrottle | null
  readonly onChanged: () => unknown
}) {
  const { t } = useTranslation()
  const direct = useContext(FileListContext)
  const [open, setOpen] = useState(false)
  const action = usePackAction(pack, onChanged)
  const active = packActive(pack)
  const name = pack.folder || pack.infoHash
  const problem = packSeedProblem(pack)
  // The open file list reloads whenever the summary shows a change.
  const version = [pack.updatedAt, pack.running, pack.waiting, pack.verified, pack.failed, pack.cancelled, pack.archived, pack.seedRequested, pack.seeding, pack.seedErrors, pack.seedPending].join(':')
  return (
    <CardShell pack tone={packTone(pack)}>
      {direct ? <>
        <h3 title={name}>{name} · {pack.total}</h3>
        <span className="text-xs text-text-muted" title={pack.accountId}>{pack.logicalId}</span>
        <SeedLocation target={pack} />
        <DriveTorrentDetails hash={pack.infoHash} domains={pack.trackerDomains} />
      </> : <>
      <div className="min-w-0">
        <h3 className="font-semibold text-text-primary text-sm leading-snug [overflow-wrap:anywhere] flex items-center gap-1.5" title={name}>
          <FolderOpen className="w-4 h-4 flex-shrink-0 text-amber-500" />{name}
        </h3>
        <div className="flex items-center gap-1.5 mt-1.5 flex-wrap">
          <DriveBadge />
          <span className="text-[10px] text-text-muted" title={pack.accountId}>{pack.logicalId}</span>
          <span className="text-[10px] text-text-muted">{formatBytes(pack.totalBytes)}</span>
          <SeedLocation target={pack} />
          <DriveTorrentDetails hash={pack.infoHash} domains={pack.trackerDomains} />
          {pack.nodes.length > 0 && (
            <span className="inline-flex items-center gap-1 text-[10px] text-text-muted">
              <Server className="w-2.5 h-2.5" />{t('publication.card.node', { node: pack.nodes.join(', ') })}
            </span>
          )}
        </div>
      </div>
      <Counts pack={pack} />
      {active > 0 && <RateChips up={pack.rateBps ?? 0} upTitle={t('publication.card.uploadRate')} />}
      <CardProgress tone={packTone(pack)} done={packDoneBytes(pack)} total={pack.totalBytes} pct={packPercent(pack)}
        eta={active > 0 ? uploadEta(t, packDoneBytes(pack), pack.totalBytes, pack.rateBps) : undefined}
        ariaLabel={active > 0 ? t('publication.progressAria', { name }) : undefined} />
      </>}
      {problem && <Notice text={t('publication.seed.notSeeding', { reason: seedReasonText(t, problem) })} />}
      {throttle && active > 0 && <ThrottleNotice throttle={throttle} />}
      {action.error && <p role="alert" className="text-xs text-red-500">{action.error}</p>}
      <div className="pack-actions flex items-center gap-2 flex-wrap">
        {!direct && <ActionButton onClick={() => setOpen(!open)} disabled={false} variant="neutral"
          icon={open ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
          label={t(open ? 'publication.pack.hideFiles' : 'publication.pack.showFiles', { count: pack.total })} />}
        {seedable && (
          <ActionButton onClick={() => action.run('seedAll')} disabled={action.busy !== null} variant="success"
            icon={<Radio className="w-3.5 h-3.5" />} label={t('publication.pack.seedAll')} title={t('publication.pack.seedHint')} />
        )}
        {(seedable || pack.seedRequested > 0) && (
          <ActionButton onClick={() => action.run('stopAll')} disabled={action.busy !== null} variant="neutral"
            icon={<Square className="w-3.5 h-3.5" />} label={t('publication.pack.stopAll')} />
        )}
        {pack.waiting + pack.running > 0 && (
          <ActionButton onClick={() => action.run('cancel')} disabled={action.busy !== null} variant="danger"
            icon={action.busy === 'cancel' ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <X className="w-3.5 h-3.5" />}
            label={t('publication.pack.cancel')} title={t('publication.pack.cancelTitle', { name })} />
        )}
        {pack.cancelled > 0 && (
          <ActionButton onClick={() => action.run('resume')} disabled={action.busy !== null} variant="success"
            icon={action.busy === 'resume' ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Play className="w-3.5 h-3.5" />}
            label={t('publication.pack.resume', { count: pack.cancelled })} />
        )}
      </div>
      {(direct || open) && <DrivePackFiles pack={pack} initialFilter={packFilterFor(tab)} seedable={seedable} version={version} onChanged={onChanged} />}
    </CardShell>
  )
}
