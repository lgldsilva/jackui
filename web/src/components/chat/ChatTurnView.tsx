import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { sameTitle, type RankedResult } from '../../lib/chatRank'
import type { TFunction } from 'i18next'
import { AlertCircle, AlertTriangle, Loader2, RefreshCw } from 'lucide-react'
import type { ChatIntent, ChatSuggestion } from '../../api/chat'
import type { TmdbMatch } from '../../api/tmdb'
import type { ChatErrorInfo, ChatStage } from '../../lib/chat'
import ChatLibraryCard from './ChatLibraryCard'
import ChatPickCard from './ChatPickCard'
import ChatPickedBanner from './ChatPickedBanner'
import ChatSearchCard from './ChatSearchCard'
import ChatSuggestCard from './ChatSuggestCard'
import { CHAT_EXAMPLES, type ChatDownload, type ChatTurn, type ResolvedTitle } from './types'

type ChatTurnViewProps = {
  readonly turn: ChatTurn
  readonly canDownloads: boolean
  readonly shouldFocus: boolean
  readonly canFocus: () => boolean
  readonly onFocused: () => void
  readonly onExample: (text: string) => void
  readonly onSearchSources: (intent: ChatIntent, resolved?: ResolvedTitle) => void
  readonly onDownload: (target: ChatDownload) => void
  readonly onPlay?: (target: ChatDownload) => void
  readonly onCheckLibrary: (suggestion: ChatSuggestion, originYear?: number) => void
  readonly onSearchSuggestion: (suggestion: ChatSuggestion, originYear?: number) => void
  readonly onPick: (turnId: number, choiceKey: string) => void
  readonly onCancelPick: (turnId: number) => void
  readonly onRetry: (turn: Extract<ChatTurn, { kind: 'error' }>) => void
}

const STAGE_ERROR_KEYS: Readonly<Record<'not_found' | 'unavailable' | 'network', Readonly<Record<ChatStage, string>>>> = {
  not_found: {
    interpreting: 'chat.errors.disabled',
    catalog: 'chat.errors.searchFailed',
    library: 'chat.errors.libraryFailed',
    search: 'chat.errors.searchFailed',
  },
  unavailable: {
    interpreting: 'chat.errors.unavailable',
    catalog: 'chat.errors.searchUnavailable',
    library: 'chat.errors.libraryUnavailable',
    search: 'chat.errors.searchUnavailable',
  },
  network: {
    interpreting: 'chat.errors.network',
    catalog: 'chat.errors.searchNetwork',
    library: 'chat.errors.libraryNetwork',
    search: 'chat.errors.searchNetwork',
  },
}

function errorKey(error: ChatErrorInfo, stage: ChatStage): string {
  if (error.kind === 'forbidden') return 'chat.errors.forbidden'
  if (error.kind === 'rate_limited') {
    return error.retryAfterSec ? 'chat.errors.rateLimitedWait' : 'chat.errors.rateLimited'
  }
  if (error.kind === 'not_found' || error.kind === 'unavailable') {
    return STAGE_ERROR_KEYS[error.kind][stage]
  }
  return STAGE_ERROR_KEYS.network[stage]
}

export default function ChatTurnView({
  turn,
  canDownloads,
  shouldFocus,
  canFocus,
  onFocused,
  onExample,
  onSearchSources,
  onDownload,
  onPlay,
  onCheckLibrary,
  onSearchSuggestion,
  onPick,
  onCancelPick,
  onRetry,
}: ChatTurnViewProps) {
  const { t } = useTranslation()
  const focusRef = useRef<HTMLDivElement | null>(null)
  const isResultTurn = turn.role === 'assistant' && turn.kind !== 'loading'

  useEffect(() => {
    if (!shouldFocus || !isResultTurn) return
    if (canFocus()) focusRef.current?.focus()
    onFocused()
  }, [shouldFocus, isResultTurn, canFocus, onFocused])

  const body = renderTurnBody({
    turn,
    canDownloads,
    onExample,
    onSearchSources,
    onDownload,
    onPlay,
    onCheckLibrary,
    onSearchSuggestion,
    onPick,
    onCancelPick,
    onRetry,
    t,
  })

  if (!isResultTurn) return body
  return (
    <div ref={focusRef} tabIndex={-1} className="outline-none focus:ring-2 focus:ring-[var(--accent)] rounded-xl">
      {body}
    </div>
  )
}

type RenderBodyArgs = Omit<ChatTurnViewProps, 'shouldFocus' | 'canFocus' | 'onFocused'> & {
  readonly t: TFunction
}

function renderTurnBody(args: RenderBodyArgs) {
  const { turn, t } = args
  if (turn.role === 'user') {
    return (
      <div className="flex justify-end">
        <div className="max-w-[85%] rounded-2xl rounded-br-sm px-4 py-2.5 text-sm break-words bg-[var(--accent)] text-[var(--on-accent)]">
          {turn.text}
        </div>
      </div>
    )
  }
  if (turn.kind === 'loading') {
    return (
      <div className="card flex items-center gap-2.5 text-sm text-text-secondary">
        <Loader2 className="w-4 h-4 animate-spin flex-shrink-0" aria-hidden />
        <span>{t(`chat.loading.${turn.stage}`)}</span>
      </div>
    )
  }
  if (turn.kind === 'pick') {
    return (
      <ChatPickCard
        turnId={turn.id}
        title={turn.intent.title}
        shown={turn.shown}
        status={turn.status}
        chosenKey={turn.chosenKey}
        onPick={args.onPick}
        onCancel={args.onCancelPick}
      />
    )
  }
  if (turn.kind === 'library') return renderLibraryTurn(turn, args.onSearchSources)
  if (turn.kind === 'search') return renderSearchTurn(turn, args.canDownloads, args.onDownload, args.onPlay)
  if (turn.kind === 'suggest') {
    return (
      <ChatSuggestCard
        suggestions={turn.suggestions}
        suggestionKeys={turn.suggestionKeys}
        posters={turn.posters}
        canDownloads={args.canDownloads}
        catalogUnchecked={turn.catalogUnchecked}
        catalogFilteredEmpty={turn.catalogFilteredEmpty}
        onCheckLibrary={(s, key) => args.onCheckLibrary(s, key !== undefined ? turn.originYears?.[key] : undefined)}
        onSearch={(s, key) => args.onSearchSuggestion(s, key !== undefined ? turn.originYears?.[key] : undefined)}
      />
    )
  }
  if (turn.kind === 'unknown') {
    return <UnknownTurn onExample={args.onExample} />
  }
  return <ErrorTurn turn={turn} onRetry={args.onRetry} />
}

function CatalogMeta({
  chosen,
  imdbId,
  unchecked,
  secondQuery,
}: {
  readonly chosen?: TmdbMatch
  readonly imdbId?: string
  readonly unchecked?: boolean
  readonly secondQuery?: string
}) {
  const { t } = useTranslation()
  if (!chosen && !unchecked && !secondQuery) return null
  return (
    <div className="space-y-2">
      {chosen && <ChatPickedBanner chosen={chosen} imdbId={imdbId} />}
      {unchecked && (
        <p className="flex items-start gap-2 text-xs rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300 px-3 py-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
          <span>{t('chat.pick.unchecked')}</span>
        </p>
      )}
      {secondQuery && (
        <p className="text-xs text-text-secondary">
          {t('chat.search.alsoSearched', { query: secondQuery })}
        </p>
      )}
    </div>
  )
}

function renderLibraryTurn(
  turn: Extract<ChatTurn, { kind: 'library' }>,
  onSearchSources: (intent: ChatIntent, resolved?: ResolvedTitle) => void,
) {
  return (
    <div className="space-y-2">
      <CatalogMeta chosen={turn.chosen} imdbId={turn.imdbId} unchecked={turn.catalogUnchecked} />
      <ChatLibraryCard
        intent={turn.intent}
        items={turn.items}
        maybe={turn.maybe}
        partial={turn.partial}
        onSearchSources={(intent) => onSearchSources({ ...intent, year: turn.userYear ?? intent.year }, turn.resolved)}
      />
    </div>
  )
}

function renderSearchTurn(
  turn: Extract<ChatTurn, { kind: 'search' }>,
  canDownload: boolean,
  onDownload: (target: ChatDownload) => void,
  onPlay?: (target: ChatDownload) => void,
) {
  const target = (result: RankedResult): ChatDownload => ({ result, intent: { ...turn.intent, doubtful: !sameTitle(result.rank) } })
  return (
    <div className="space-y-2">
      <CatalogMeta
        chosen={turn.chosen}
        imdbId={turn.imdbId}
        unchecked={turn.catalogUnchecked}
        secondQuery={turn.secondQuery}
      />
      <ChatSearchCard
        intent={turn.intent}
        query={turn.query}
        ranked={turn.ranked}
        canDownload={canDownload}
        secondQueryFailed={turn.secondQueryFailed}
        resultQueries={turn.resultQueries}
        onDownload={result => onDownload(target(result))}
        onPlay={onPlay && (result => onPlay(target(result)))}
      />
    </div>
  )
}

function UnknownTurn({ onExample }: { readonly onExample: (text: string) => void }) {
  const { t } = useTranslation()
  return (
    <div className="card space-y-3">
      <p className="text-sm text-text-primary">{t('chat.unknown.body')}</p>
      <div className="flex flex-wrap gap-2">
        {CHAT_EXAMPLES.map((key) => {
          const label = t(key)
          return (
            <button
              key={key}
              type="button"
              onClick={() => onExample(label)}
              className="btn-secondary min-h-[40px] text-xs text-left"
            >
              {label}
            </button>
          )
        })}
      </div>
    </div>
  )
}

function ErrorTurn({
  turn,
  onRetry,
}: {
  readonly turn: Extract<ChatTurn, { kind: 'error' }>
  readonly onRetry: (turn: Extract<ChatTurn, { kind: 'error' }>) => void
}) {
  const { t } = useTranslation()
  const canRetry = Boolean(turn.retryIntent || turn.retryText) && (
    turn.error.kind === 'rate_limited' || turn.error.kind === 'unavailable' || turn.error.kind === 'network'
  )
  return (
    <div role="alert" className="card border-red-500/40 bg-red-500/5 space-y-2.5">
      <div className="flex items-start gap-2.5 text-sm text-red-700 dark:text-red-300">
        <AlertCircle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
        <span>{t(errorKey(turn.error, turn.stage), { seconds: turn.error.retryAfterSec ?? 0 })}</span>
      </div>
      {canRetry && (
        <button
          type="button"
          onClick={() => onRetry(turn)}
          className="btn-secondary min-h-[40px] text-xs inline-flex items-center gap-1.5"
        >
          <RefreshCw className="w-3.5 h-3.5" aria-hidden />
          {t('common.retry')}
        </button>
      )}
    </div>
  )
}
