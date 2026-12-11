import { useTranslation } from 'react-i18next'
import { AlertCircle, CheckCircle2, Cloud, Loader2, Radio, Server, Square, X } from 'lucide-react'
import type { Publication } from '../../api/publication'
import { publicationTone, type PublicationTone } from '../../lib/publication'
import { isCancellable, progressPercent } from '../../lib/driveDirect'
import { seedAction, seedStatus, type SeedStatus } from '../../lib/drivePublications'
import { nodeBadge } from '../../lib/publicationNodes'
import { formatBytes } from '../../lib/format'
import { ActionButton } from '../downloads/ActionButton'
import { ArchiveButton } from '../downloads/ArchiveActions'
import { isArchived } from '../../lib/archive'
import type { SeedToggle } from './usePublicationActions'

const pill = 'inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-md border font-medium'

const borderByTone: Record<PublicationTone, string> = {
  ok: 'border-green-500/30 hover:border-green-500/50',
  error: 'border-red-500/30 hover:border-red-500/50',
  pending: 'border-cyan-500/30 hover:border-cyan-500/50',
}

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

function SeedBadge({ status }: { readonly status: SeedStatus }) {
  const { t } = useTranslation()
  if (status === 'seeding') {
    return <span className={`${pill} bg-violet-500/15 text-violet-700 dark:text-violet-300 border-violet-500/30`}><Radio className="w-3 h-3" /> {t('publication.seed.seeding')}</span>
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

export function ProgressBar({ pct, name }: { readonly pct: number; readonly name: string }) {
  const { t } = useTranslation()
  return (
    <div className="flex items-center gap-2">
      <div className="h-2 flex-1 bg-surface-tertiary dark:bg-surface/80 rounded-full overflow-hidden" role="progressbar"
        aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} aria-label={t('publication.progressAria', { name })}>
        <div className="h-full rounded-full bg-gradient-to-r from-cyan-500 to-blue-400 transition-all duration-500" style={{ width: `${pct}%` }} />
      </div>
      <span className="text-xs text-text-muted flex-shrink-0">{pct}%</span>
    </div>
  )
}

function Notice({ text }: { readonly text: string }) {
  return (
    <div className="flex items-start gap-2 text-xs text-red-700 dark:text-red-300 bg-red-500/10 border border-red-500/20 rounded-lg px-3 py-2">
      <AlertCircle className="w-3.5 h-3.5 flex-shrink-0 mt-0.5" />
      <span className="break-all">{text}</span>
    </div>
  )
}

type CardProps = {
  readonly p: Publication
  readonly name: string
  readonly seedable: boolean
  readonly busy: boolean
  readonly onCancel: (id: string) => void
  readonly onSeed: (id: string, action: SeedToggle) => void
  /** archived=true archives, false unarchives; undefined hides the button. */
  readonly onArchive?: (id: string, archived: boolean) => void
}

function CardActions({ p, name, seedable, busy, onCancel, onSeed, onArchive }: CardProps) {
  const { t } = useTranslation()
  const seed = seedAction(p, seedable)
  const archived = isArchived(p)
  if (!isCancellable(p.state) && !seed && !onArchive) return null
  return (
    <div className="flex items-center gap-2 pt-1 flex-wrap">
      {seed === 'start' && (
        <ActionButton onClick={() => onSeed(p.id, 'start')} disabled={busy} variant="success"
          icon={<Radio className="w-3.5 h-3.5" />} label={t('publication.seed.start')} title={t('publication.seed.startTitle')} />
      )}
      {seed === 'stop' && (
        <ActionButton onClick={() => onSeed(p.id, 'stop')} disabled={busy} variant="neutral"
          icon={<Square className="w-3.5 h-3.5" />} label={t('publication.seed.stop')} />
      )}
      {isCancellable(p.state) && (
        <ActionButton onClick={() => onCancel(p.id)} disabled={busy} variant="danger"
          icon={busy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <X className="w-3.5 h-3.5" />}
          label={t('publication.cancel')} title={t('publication.cancelAria', { name })} />
      )}
      {onArchive && <ArchiveButton archived={archived} onClick={() => onArchive(p.id, !archived)} disabled={busy} />}
    </div>
  )
}

// DrivePublicationCard shows one Drive publication like a download card:
// Google Drive tag, state, size, upload progress, failure, seed status and
// the cancel / seed-from-Drive actions.
export function DrivePublicationCard(props: CardProps) {
  const { t } = useTranslation()
  const { p, name } = props
  const tone = publicationTone(p.state)
  const pct = tone === 'pending' ? progressPercent(p.progressBytes, p.contentSize) : null
  const failure = tone === 'error' && p.failure && p.failure !== 'cancelled' ? p.failure : ''
  return (
    <div className={`relative overflow-hidden rounded-xl border ${borderByTone[tone]} bg-card dark:bg-gradient-to-br dark:from-gray-800/80 dark:to-gray-900/60 backdrop-blur-sm p-4 flex flex-col gap-3 transition-all duration-300`}>
      <div className="min-w-0">
        <h3 className="font-semibold text-text-primary text-sm leading-snug [overflow-wrap:anywhere]" title={name}>{name}</h3>
        <div className="flex items-center gap-1.5 mt-1.5 flex-wrap">
          <DriveBadge />
          <StateBadge p={p} />
          <SeedBadge status={seedStatus(p)} />
          <span className="text-[10px] text-text-muted" title={p.accountId}>{p.logicalId}</span>
          {p.contentSize > 0 && <span className="text-[10px] text-text-muted">{formatBytes(p.contentSize)}</span>}
          <NodeTag p={p} />
        </div>
      </div>
      {pct !== null && <ProgressBar pct={pct} name={name} />}
      {failure && <Notice text={failure} />}
      {p.seedError && <Notice text={t('publication.seed.failed', { reason: p.seedError })} />}
      <CardActions {...props} />
    </div>
  )
}
