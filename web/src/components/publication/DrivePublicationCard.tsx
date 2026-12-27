import { useGoals } from '../../lib/seedGoals'
import { useContext } from 'react'
import { DriveTorrentDetails } from './DriveTorrentDetails'
import { usePublication } from './PublicationContext'
import { destinationKey, type DestinationRef, isProtectedSource, protectedSourceKey, publicationTone, type PublicationTone } from '../../lib/publication'
import { amigos } from '../../lib/trackerScope'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { AlertCircle, CheckCircle2, Cloud, Loader2, Radio, Server, Square, X } from 'lucide-react'
import type { Publication } from '../../api/publication'
import { isCancellable, progressPercent } from '../../lib/driveDirect'
import { hashOfAsset, seedAction, seedStatus, type SeedStatus } from '../../lib/drivePublications'
import { nodeBadge } from '../../lib/publicationNodes'
import { formatBytes, formatDurationShort } from '../../lib/format'
import { CardProgress, CardShell, FileListContext, RateChips, type CardTone } from '../downloads/CardParts'
import { ActionButton } from '../downloads/ActionButton'
import { SavePublicationButtons } from '../downloads/SaveFileButtons'
import { savablePublication } from '../../lib/saveToDevice'
import { ArchiveButton } from '../downloads/ArchiveActions'
import { isArchived } from '../../lib/archive'
import { isQuietReason, pubSeedProblem, seedReasonText } from '../../lib/seedReason'
import type { SeedToggle } from './usePublicationActions'

const pill = 'inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-md border font-medium'

// DriveBadge tags a card in the Downloads list as a Google Drive publication
// (or, with seed, a download row that seeds one from the Drive mount).
export function DriveBadge({ seed = false }: { readonly seed?: boolean }) {
  const { t } = useTranslation()
  return (
    <span className="inline-flex items-center gap-1 text-[10px] font-bold uppercase tracking-wider px-2 py-0.5 rounded-md bg-gradient-to-r from-amber-500/20 to-yellow-500/20 text-amber-700 dark:text-amber-300 border border-amber-500/30">
      <Cloud className="w-2.5 h-2.5" />
      {t(seed ? 'publication.card.driveSeedTag' : 'publication.card.driveTag')}
    </span>
  )
}

function StateBadge({ p }: { readonly p: Publication }) {
  const { t } = useTranslation()
  const tone = publicationTone(p.state)
  const label = p.failure === 'cancelled' ? t('publication.cancelled') : t(`publication.state.${tone}`)
  if (tone === 'ok') {
    return <span className={`${pill} bg-green-500/15 text-green-700 dark:text-green-300 border-green-500/30`}><CheckCircle2 className="w-3 h-3" /> {label}</span>
  }
  if (tone === 'error') {
    return <span className={`${pill} bg-red-500/15 text-red-700 dark:text-red-300 border-red-500/30`}><AlertCircle className="w-3 h-3" /> {label}</span>
  }
  return <span className={`${pill} bg-cyan-500/15 text-cyan-700 dark:text-cyan-300 border-cyan-500/30`}><Loader2 className="w-3 h-3 animate-spin" /> {label}</span>
}

export function SeedLocation({ target }: { readonly target: DestinationRef }) {
  const ctx = usePublication()
  const node = ctx?.destinations.find(d => destinationKey(d) === destinationKey(target))?.seedNode
  return node ? <span className="text-xs text-text-muted">Seed · {node}</span> : null
}

function SeedBadge({ status }: { readonly status: SeedStatus }) {
  const { t } = useTranslation()
  if (status === 'seeding') {
    return <span className={`${pill} bg-violet-500/15 text-violet-700 dark:text-violet-300 border-violet-500/30`}><Radio className="w-3 h-3" /> {t('publication.seed.seeding')}</span>
  }
  if (status === 'blocked') {
    return <span className={`${pill} bg-red-500/15 text-red-700 dark:text-red-300 border-red-500/30`}><AlertCircle className="w-3 h-3" /> {t('publication.seed.blocked')}</span>
  }
  if (status === 'waiting' || status === 'stopping') {
    return <span className={`${pill} bg-surface-tertiary/50 text-text-primary border-strong/50`}><Loader2 className="w-3 h-3 animate-spin" /> {t(`publication.seed.${status}`)}</span>
  }
  return null
}

// NodeTag names the node running the publication (marked when picked).
function NodeTag({ p }: { readonly p: Publication }) {
  const { t } = useTranslation()
  const badge = nodeBadge(p)
  if (!badge) return null
  return (
    <span className="inline-flex items-center gap-1 text-[10px] text-text-muted">
      <Server className="w-2.5 h-2.5" />
      {t(badge.key, { node: badge.node })}
    </span>
  )
}

export function Notice({ text }: { readonly text: string }) {
  return (
    <div className="flex items-start gap-2 text-xs text-red-700 dark:text-red-300 bg-red-500/10 border border-red-500/20 rounded-lg px-3 py-2">
      <AlertCircle className="w-3.5 h-3.5 flex-shrink-0 mt-0.5" />
      <span className="break-all">{text}</span>
    </div>
  )
}

type CardProps = {
  readonly p: Publication
  readonly packHash?: string
  readonly name: string
  readonly seedable: boolean
  readonly busy: boolean
  readonly onCancel: (id: string) => void
  readonly onSeed: (id: string, action: SeedToggle) => void
  /** archived=true archives, false unarchives; undefined hides the button. */
  readonly onArchive?: (id: string, archived: boolean) => void
}

function CardActions({ p, packHash, name, seedable, busy, onCancel, onSeed, onArchive }: CardProps) {
  const { t } = useTranslation()
  const goals = useGoals()
  const approve = async () => {
    const risk = p.trackerDomains?.some(amigos)
    const infoHash = packHash || hashOfAsset(p.assetId)
    let warning: string | null
    if (goals) warning = await goals.warning([{ infoHash, name, risk }])
    else warning = risk ? t('downloads.page.hrWarning') : ''
    return warning !== null && (!warning || window.confirm(warning))
  }
  const seed = seedAction(p, seedable)
  const archived = isArchived(p)
  if (!isCancellable(p.state) && !seed && !onArchive && !savablePublication(p)) return null
  return (
    <div className="flex items-center gap-2 file-actions pt-1 flex-wrap">
      <SavePublicationButtons p={p} name={name} busy={busy} />
      {seed === 'start' && (
        <ActionButton onClick={() => onSeed(p.id, 'start')} disabled={busy} variant="success"
          icon={<Radio className="w-3.5 h-3.5" />} label={t('publication.seed.start')} title={t('publication.seed.startTitle')} />
      )}
      {seed === 'stop' && (
        <ActionButton onClick={async () => await approve() && onSeed(p.id, 'stop')} disabled={busy} variant="neutral"
          icon={<Square className="w-3.5 h-3.5" />} label={t('publication.seed.stop')} />
      )}
      {isCancellable(p.state) && (
        <ActionButton onClick={async () => await approve() && onCancel(p.id)} disabled={busy} variant="danger"
          icon={busy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <X className="w-3.5 h-3.5" />}
          label={t('publication.cancel')} title={t('publication.cancelAria', { name })} />
      )}
      {onArchive && <ArchiveButton archived={archived} onClick={async () => (archived || await approve()) && onArchive(p.id, !archived)} disabled={busy} />}
    </div>
  )
}

// toneOf maps a publication state to the card tone a download would have.
function toneOf(tone: PublicationTone): CardTone {
  if (tone === 'ok') return 'completed'
  if (tone === 'error') return 'failed'
  return 'active'
}

// uploadEta is the time left of an upload at its current speed ('' unknown).
export function uploadEta(t: TFunction, done: number | undefined, total: number, rate: number | undefined): string {
  if (done === undefined || !rate || rate <= 0 || total <= done) return ''
  return t('downloads.page.etaRemaining', { time: formatDurationShort((total - done) / rate) })
}

// DrivePublicationCard shows one Drive publication laid out like a download
// card (CardParts): name and badges (Google Drive, state, seed, destination,
// node), the upload speed, the progress bar with bytes and ETA, the failure,
// and the cancel / seed-from-Drive / archive actions.
export function DrivePublicationCard(props: CardProps) {
  const { t } = useTranslation()
  const inPack = useContext(FileListContext) === 'pack'
  const { p, name } = props
  const tone = publicationTone(p.state)
  const running = tone === 'pending'
  const pct = running ? progressPercent(p.progressBytes, p.contentSize) : null
  const done = tone === 'ok' ? p.contentSize : (p.progressBytes ?? 0)
  const problem = pubSeedProblem(p)
  const failure = tone === 'error' && p.failure && p.failure !== 'cancelled' ? p.failure : ''
  return (
    <CardShell tone={toneOf(tone)}>
      {inPack ? <div className="dm-file-name">
        <h3 title={name}>{name}</h3>
        <div className="flex flex-wrap items-center">
          <StateBadge p={p} />
          <SeedBadge status={seedStatus(p)} />
          {running && <NodeTag p={p} />}
        </div>
      </div> : <div className="min-w-0">
        <h3 className="font-semibold text-text-primary text-sm leading-snug [overflow-wrap:anywhere]" title={name}>{name}</h3>
        <div className="flex items-center gap-1.5 mt-1.5 flex-wrap">
          <DriveBadge />
          <StateBadge p={p} />
          <SeedBadge status={seedStatus(p)} />
          <span className="text-[10px] text-text-muted" title={p.accountId}>{p.logicalId}</span>
          <NodeTag p={p} />
          <DriveTorrentDetails hash={hashOfAsset(p.assetId)} domains={p.trackerDomains} />
          {p.sourceMode === 'swarm' && <SeedLocation target={p} />}
        </div>
      </div>}
      {running && <RateChips up={p.rateBps ?? 0} upTitle={t('publication.card.uploadRate')} />}
      {(pct !== null || tone === 'ok') && (
        <CardProgress tone={toneOf(tone)} done={done} total={p.contentSize} pct={tone === 'ok' ? 100 : (pct ?? 0)}
          eta={running ? uploadEta(t, p.progressBytes, p.contentSize, p.rateBps) : undefined}
          ariaLabel={t('publication.progressAria', { name })} />
      )}
      {pct === null && tone !== 'ok' && p.contentSize > 0 && (
        <span className="file-progress text-xs text-text-muted">{formatBytes(p.contentSize)}</span>
      )}
      {failure && <Notice text={isProtectedSource(failure) ? t(protectedSourceKey) : failure} />}
      {problem && <Notice text={t('publication.seed.notSeeding', { reason: seedReasonText(t, problem) })} />}
      {!problem && p.seedError && (isQuietReason(p.seedError)
        ? <p className="text-xs text-text-muted">{seedReasonText(t, p.seedError)}</p>
        : <Notice text={t('publication.seed.failed', { reason: seedReasonText(t, p.seedError) })} />)}
      <CardActions {...props} />
    </CardShell>
  )
}
