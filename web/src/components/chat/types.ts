import type { ChatIntent, ChatPrevious, ChatSuggestion } from '../../api/chat'
import type { SearchResult } from '../../api/client'
import type { TmdbMatch } from '../../api/tmdb'
import type { ManagerFile } from '../downloads/manager/filesApi'
import type { ChatErrorInfo, ChatStage } from '../../lib/chat'

// The server reads the year from the query: Dune (1984) is not Dune (2021).
export const posterKey = (s: ChatSuggestion) => (s.year > 0 ? `${s.title} ${s.year}` : s.title)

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
      readonly kind: 'library'
      readonly intent: ChatIntent
      readonly items: ManagerFile[]
      readonly maybe: ManagerFile[]
      readonly partial: boolean
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'search'
      readonly intent: ChatIntent
      readonly query: string
      readonly items: SearchResult[]
      readonly totalGroups: number
      readonly filterRelaxed: boolean
    }
  | {
      readonly id: number
      readonly role: 'assistant'
      readonly kind: 'suggest'
      readonly intent: ChatIntent
      readonly suggestions: ChatSuggestion[]
      readonly posters: Readonly<Record<string, TmdbMatch | null>>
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
    }

export const CHAT_EXAMPLES = [
  'chat.examples.library',
  'chat.examples.search',
  'chat.examples.suggest',
] as const
