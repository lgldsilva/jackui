import { useTranslation } from 'react-i18next'
import { AlertCircle, Loader2, RefreshCw } from 'lucide-react'
import type { ChatIntent, ChatSuggestion } from '../../api/chat'
import type { SearchResult } from '../../api/client'
import type { ChatErrorInfo, ChatStage } from '../../lib/chat'
import ChatLibraryCard from './ChatLibraryCard'
import ChatSearchCard from './ChatSearchCard'
import ChatSuggestCard from './ChatSuggestCard'
import { CHAT_EXAMPLES, type ChatTurn } from './types'

type ChatTurnViewProps = {
  readonly turn: ChatTurn
  readonly canDownloads: boolean
  readonly onExample: (text: string) => void
  readonly onSearchSources: (intent: ChatIntent) => void
  readonly onDownload: (result: SearchResult) => void
  readonly onCheckLibrary: (suggestion: ChatSuggestion) => void
  readonly onSearchSuggestion: (suggestion: ChatSuggestion) => void
  readonly onRetry: (turn: Extract<ChatTurn, { kind: 'error' }>) => void
}

const STAGE_ERROR_KEYS: Readonly<Record<'not_found' | 'unavailable' | 'network', Readonly<Record<ChatStage, string>>>> = {
  not_found: {
    interpreting: 'chat.errors.disabled',
    library: 'chat.errors.libraryFailed',
    search: 'chat.errors.searchFailed',
  },
  unavailable: {
    interpreting: 'chat.errors.unavailable',
    library: 'chat.errors.libraryUnavailable',
    search: 'chat.errors.searchUnavailable',
  },
  network: {
    interpreting: 'chat.errors.network',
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
  onExample,
  onSearchSources,
  onDownload,
  onCheckLibrary,
  onSearchSuggestion,
  onRetry,
}: ChatTurnViewProps) {
  const { t } = useTranslation()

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

  if (turn.kind === 'library') {
    return (
      <ChatLibraryCard
        intent={turn.intent}
        items={turn.items}
        maybe={turn.maybe}
        partial={turn.partial}
        onSearchSources={onSearchSources}
      />
    )
  }

  if (turn.kind === 'search') {
    return (
      <ChatSearchCard
        intent={turn.intent}
        query={turn.query}
        items={turn.items}
        totalGroups={turn.totalGroups}
        filterRelaxed={turn.filterRelaxed}
        canDownload={canDownloads}
        onDownload={onDownload}
      />
    )
  }

  if (turn.kind === 'suggest') {
    return (
      <ChatSuggestCard
        suggestions={turn.suggestions}
        posters={turn.posters}
        canDownloads={canDownloads}
        onCheckLibrary={onCheckLibrary}
        onSearch={onSearchSuggestion}
      />
    )
  }

  if (turn.kind === 'unknown') {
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
