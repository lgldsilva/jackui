import { createContext, useContext, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDownCircle, ArrowUpCircle, Clock, Users } from 'lucide-react'
import { formatBytesPair, formatRate } from '../../lib/format'

// Pieces every card of the Downloads list is built from (download rows and
// Google Drive uploads alike), so they all read the same way: the frame, the
// live speed chips and the progress bar with its bytes line.

export type CardTone = 'active' | 'completed' | 'failed' | 'paused' | 'moving'

const borderByTone: Record<CardTone, string> = {
  completed: 'border-green-500/30 hover:border-green-500/50',
  failed: 'border-red-500/30 hover:border-red-500/50',
  moving: 'border-amber-500/30 hover:border-amber-500/50',
  paused: 'border-strong/50 hover:border-strong/60',
  active: 'border-cyan-500/30 hover:border-cyan-500/50',
}

const barByTone: Record<CardTone, string> = {
  completed: 'from-green-500 to-emerald-400',
  failed: 'from-red-500 to-rose-400',
  moving: 'from-amber-500 to-yellow-400',
  paused: 'from-gray-600 to-gray-500',
  active: 'from-cyan-500 to-blue-400',
}

// The manager already shows aggregate progress and owns the scrolling panel.
export const FileListContext = createContext<'pack' | 'single' | null>(null)

// CardShell is the card frame, its border colored by tone.
export function CardShell({ tone, children, pack }: { readonly pack?: boolean; readonly tone: CardTone; readonly children: ReactNode }) {
  if (useContext(FileListContext)) {
    return <div className={pack ? 'dm-pack' : 'dm-file-row'}>{children}</div>
  }
  return (
    <div className={`
      relative overflow-hidden rounded-xl border ${borderByTone[tone]}
      bg-card dark:bg-gradient-to-br dark:from-gray-800/80 dark:to-gray-900/60 backdrop-blur-sm
      p-3 flex flex-col gap-2 transition-all duration-300
    `}>
      {children}
    </div>
  )
}

const chip = 'flex items-center gap-1 px-2 py-0.5 rounded-full font-mono tabular-nums'

// RateChips shows the live speeds (and peers): a chip only for what is
// given; nothing when every value given is zero.
export function RateChips({ down, up, peers, seeders, upTitle }: {
  readonly down?: number
  readonly up?: number
  readonly peers?: number
  readonly seeders?: number
  readonly upTitle?: string
}) {
  const { t } = useTranslation()
  if (!(down || up || peers)) return null
  return (
    <div className="flex items-center gap-2 flex-wrap text-sm">
      {down !== undefined && (
        <span className={`${chip} ${down > 0 ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30' : 'text-text-muted'}`}
          title={t('downloads.page.torrentDownload')}>
          <ArrowDownCircle className="w-3.5 h-3.5" />
          {formatRate(down)}
        </span>
      )}
      {up !== undefined && (
        <span className={`${chip} ${up > 0 ? 'bg-violet-500/15 text-violet-700 dark:text-violet-300 border border-violet-500/30' : 'text-text-muted'}`}
          title={upTitle ?? t('downloads.page.torrentUploadSeeding')}>
          <ArrowUpCircle className="w-3.5 h-3.5" />
          {formatRate(up)}
        </span>
      )}
      {peers !== undefined && (
        <span className={`${chip} bg-blue-500/10 text-blue-700 dark:text-blue-300 border border-blue-500/20`}
          title={t('downloads.page.peersSeedersSwarm')}>
          <Users className="w-3.5 h-3.5" />
          {peers}{(seeders ?? 0) > 0 && <span className="text-text-muted"> / {seeders}</span>}
        </span>
      )}
    </div>
  )
}

// CardProgress is the progress bar with its line below: bytes done of the
// total and the percentage on the left (plus `extra`), then the ETA while it
// runs and the `status` note (moving, completed, ...) on the right.
export function CardProgress({ tone, done, total, pct, extra, eta, status, ariaLabel }: {
  readonly tone: CardTone
  readonly done: number
  readonly total: number
  /** 0-100. */
  readonly pct: number
  readonly extra?: ReactNode
  readonly eta?: string
  readonly status?: ReactNode
  /** Makes the bar an accessible progressbar with this name. */
  readonly ariaLabel?: string
}) {
  const bounded = Math.max(0, Math.min(100, pct))
  const a11y = ariaLabel
    ? { role: 'progressbar', 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-valuenow': Math.floor(bounded), 'aria-label': ariaLabel }
    : {}
  return (
    <div className="file-progress">
      <div className="h-2 bg-surface-tertiary dark:bg-surface/80 rounded-full overflow-hidden" {...a11y}>
        <div
          className={`h-full rounded-full bg-gradient-to-r ${barByTone[tone]} transition-all duration-500 ease-out`}
          style={{ width: `${bounded.toFixed(1)}%` }}
        />
      </div>
      <div className="flex items-center justify-between mt-2 text-xs text-text-secondary">
        <span className="text-text-primary font-medium">
          {formatBytesPair(done, total)}
          <span className="text-text-muted ml-1">({bounded.toFixed(1)}%)</span>
          {extra}
        </span>
        {eta && (
          <span className="flex items-center gap-1 text-text-muted">
            <Clock className="w-3 h-3" /> {eta}
          </span>
        )}
        {status}
      </div>
    </div>
  )
}

// cardToneOf maps a download row's status to its card tone.
export function cardToneOf(status: string): CardTone {
  switch (status) {
    case 'completed': return 'completed'
    case 'failed': return 'failed'
    case 'paused': return 'paused'
    case 'moving': return 'moving'
    default: return 'active'
  }
}
