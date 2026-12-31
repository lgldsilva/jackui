import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Film, Tv } from 'lucide-react'
import type { TmdbMatch } from '../../api/tmdb'
import { candidateKey } from '../../lib/chatPick'
import type { PickStatus } from './types'

type ChatPickCardProps = {
  readonly turnId: number
  readonly title: string
  readonly shown: readonly TmdbMatch[]
  readonly status: PickStatus
  readonly chosenKey?: string
  readonly onPick: (turnId: number, choiceKey: string) => void
  readonly onCancel: (turnId: number) => void
}

function optionAriaLabel(candidate: TmdbMatch, t: TFunction): string {
  const kindLabel = candidate.kind === 'tv' ? t('chat.suggest.tv') : t('chat.suggest.movie')
  if (candidate.year > 0) {
    return t('chat.pick.optionLabel', { title: candidate.title, year: candidate.year, kind: kindLabel })
  }
  return t('chat.pick.optionLabelNoYear', { title: candidate.title, kind: kindLabel })
}

export default function ChatPickCard({
  turnId,
  title,
  shown,
  status,
  chosenKey,
  onPick,
  onCancel,
}: ChatPickCardProps) {
  const { t } = useTranslation()
  const headingId = useId()
  const disabled = status !== 'open'

  const handleKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
    if (e.key === 'Escape' && status === 'open') {
      e.preventDefault()
      onCancel(turnId)
    }
  }

  return (
    <section
      role="group"
      aria-labelledby={headingId}
      onKeyDown={handleKeyDown}
      className="card space-y-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 id={headingId} className="text-sm font-semibold text-text-primary">
          {t('chat.pick.heading')}
        </h3>
        {status === 'chosen' && (
          <span className="text-xs text-text-secondary">{t('chat.pick.chosenLabel')}</span>
        )}
        {status === 'expired' && (
          <span className="text-xs text-text-muted">{t('chat.pick.expiredLabel')}</span>
        )}
        {status === 'canceled' && (
          <span className="text-xs text-text-muted">{t('chat.pick.canceledLabel')}</span>
        )}
      </div>

      {status === 'open' && (
        <p role="status" className="sr-only">
          {t('chat.pick.announce', { title })}
        </p>
      )}

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
        {shown.map((candidate) => {
          const key = candidateKey(candidate)
          const selected = status === 'chosen' && chosenKey === key
          return (
            <PickOptionButton
              key={key}
              candidate={candidate}
              disabled={disabled}
              selected={selected}
              onClick={() => onPick(turnId, key)}
            />
          )
        })}
      </div>

      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          disabled={disabled}
          onClick={() => onPick(turnId, 'raw')}
          className={`btn-secondary min-h-[44px] text-sm focus:outline-none focus:ring-2 focus:ring-[var(--accent)] disabled:opacity-50 disabled:cursor-not-allowed ${
            status === 'chosen' && chosenKey === 'raw' ? 'ring-2 ring-[var(--accent)]' : ''
          }`}
        >
          {t('chat.pick.useTyped')}
        </button>
        <button
          type="button"
          disabled={disabled}
          onClick={() => onCancel(turnId)}
          className="btn-secondary min-h-[44px] text-sm focus:outline-none focus:ring-2 focus:ring-[var(--accent)] disabled:opacity-50 disabled:cursor-not-allowed"
        >
          {t('chat.pick.cancel')}
        </button>
      </div>
    </section>
  )
}

function PickOptionButton({
  candidate,
  disabled,
  selected,
  onClick,
}: {
  readonly candidate: TmdbMatch
  readonly disabled: boolean
  readonly selected: boolean
  readonly onClick: () => void
}) {
  const { t } = useTranslation()
  const KindIcon = candidate.kind === 'tv' ? Tv : Film
  const kindLabel = candidate.kind === 'tv' ? t('chat.suggest.tv') : t('chat.suggest.movie')
  const metaParts = [candidate.year > 0 ? String(candidate.year) : '', kindLabel].filter(Boolean)
  const borderClass = selected
    ? 'border-[var(--accent)] ring-2 ring-[var(--accent)]'
    : 'border-default hover:border-[var(--accent)]'

  return (
    <button
      type="button"
      disabled={disabled}
      aria-label={optionAriaLabel(candidate, t)}
      onClick={onClick}
      className={`text-left rounded-xl border bg-surface-secondary p-2.5 flex gap-3 transition-colors min-h-[44px] focus:outline-none focus:ring-2 focus:ring-[var(--accent)] disabled:opacity-60 disabled:cursor-not-allowed ${borderClass}`}
    >
      <div className="w-14 aspect-[2/3] flex-shrink-0 rounded-md bg-surface-tertiary flex items-center justify-center overflow-hidden">
        {candidate.posterUrl ? (
          <img src={candidate.posterUrl} alt="" className="w-full h-full object-cover" loading="lazy" />
        ) : (
          <KindIcon className="w-5 h-5 text-text-muted" aria-hidden />
        )}
      </div>
      <div className="min-w-0 flex-1 space-y-1">
        <p className="text-sm font-semibold text-text-primary break-words">{candidate.title}</p>
        <p className="text-xs text-text-secondary">{metaParts.join(' · ')}</p>
        {candidate.overview && (
          <p className="text-xs text-text-muted line-clamp-3">{candidate.overview}</p>
        )}
      </div>
    </button>
  )
}
