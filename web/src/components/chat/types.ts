import type { SearchResult } from '../../api/client'
import type { ChatIntent, ChatPrevious, ChatSuggestion } from '../../api/chat'
import type { TmdbMatch } from '../../api/tmdb'
import type { ManagerFile } from '../downloads/manager/filesApi'
import type { ChatErrorInfo, ChatStage } from '../../lib/chat'
import type { FileIntent } from '../../lib/chatFiles'
import type { RankedSearch } from '../../lib/chatRank'

// Kept as a re-export so existing chat components keep a single import site.
export { suggestionKey as posterKey } from '../../lib/chatPick'

/** What the catalog, or the person, said about the title of a request. */
export type ResolvedTitle = {
  readonly chosen?: TmdbMatch
  readonly candidates: readonly TmdbMatch[]
  readonly catalogUnchecked: boolean
}

export type ChatDownload = { readonly result: SearchResult; readonly intent: ChatIntent & FileIntent }

export type PickStatus = 'open' | 'chosen' | 'expired' | 'canceled'

export type ChatTurn =
  | {
      readonly id: number
      readonly role: 'user'
      readonly text: string
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'loading'
      readonly stage: ChatStage
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'pick'
      readonly intent: ChatIntent
      readonly shown: readonly TmdbMatch[]
      readonly status: PickStatus
      readonly chosenKey?: string
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'library'
      readonly intent: ChatIntent
      readonly userYear?: number
      readonly items: ManagerFile[]
      readonly maybe: ManagerFile[]
      readonly partial: boolean
      readonly resolved?: ResolvedTitle
      readonly chosen?: TmdbMatch
      readonly imdbId?: string
      readonly catalogUnchecked?: boolean
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'search'
      readonly intent: ChatIntent
      readonly query: string
      readonly ranked: RankedSearch
      readonly chosen?: TmdbMatch
      readonly imdbId?: string
      readonly catalogUnchecked?: boolean
      readonly secondQuery?: string
      readonly secondQueryFailed?: string
      readonly resultQueries?: readonly string[]
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'suggest'
      readonly intent: ChatIntent
      readonly suggestions: ChatSuggestion[]
      readonly suggestionKeys?: readonly string[]
      readonly originYears?: Readonly<Record<string, number>>
      readonly posters: Readonly<Record<string, TmdbMatch | null>>
      readonly catalogUnchecked?: boolean
      readonly catalogFilteredEmpty?: boolean
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'unknown'
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'error'
      readonly error: ChatErrorInfo
      readonly stage: ChatStage
      readonly retryText?: string
      readonly retryPrevious?: ChatPrevious
      readonly retryIntent?: ChatIntent
      readonly retryUserYear?: number
      readonly retryResolved?: ResolvedTitle
    }

export const CHAT_EXAMPLES = [
  'chat.examples.library',
  'chat.examples.search',
  'chat.examples.suggest',
] as const
