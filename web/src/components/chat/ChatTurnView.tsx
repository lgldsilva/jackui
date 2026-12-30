import { useTranslation } from 'react-i18next'
import { AlertCircle, Loader2, RefreshCw } from 'lucide-react'
import type { ChatIntent, ChatSuggestion } from '../../api/chat'
import type { SearchResult } from '../../api/client'
import type { ChatErrorInfo } from '../../lib/chat'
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
  readonly onRetry: (text: string) => void
}

function errorKey(error: ChatErrorInfo): string {
  switch (error.kind) {
    case 'forbidden':
      return 'chat.errors.forbidden'
    case 'rate_limited':
      return error.retryAfterSec ? 'chat.errors.rateLimitedWait' : 'chat.errors.rateLimited'
    case 'not_found':
      return 'chat.errors.disabled'
    case 'unavailable':
      return 'chat.errors.unavailable'
    default:
      return 'chat.errors.network'
  }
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

  const canRetry = Boolean(turn.retryText) && (
    turn.error.kind === 'rate_limited' || turn.error.kind === 'unavailable' || turn.error.kind === 'network'
  )
  return (
    <div role="alert" className="card border-red-500/40 bg-red-500/5 space-y-2.5">
      <div className="flex items-start gap-2.5 text-sm text-red-700 dark:text-red-300">
        <AlertCircle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
        <span>{t(errorKey(turn.error), { seconds: turn.error.retryAfterSec ?? 0 })}</span>
      </div>
      {canRetry && turn.retryText && (
        <button
          type="button"
          onClick={() => onRetry(turn.retryText!)}
          className="btn-secondary min-h-[40px] text-xs inline-flex items-center gap-1.5"
        >
          <RefreshCw className="w-3.5 h-3.5" aria-hidden />
          {t('common.retry')}
        </button>
      )}
    </div>
  )
}
