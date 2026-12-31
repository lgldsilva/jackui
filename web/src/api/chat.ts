import { api } from './http'

export type ChatAction = 'library' | 'search' | 'suggest' | 'unknown'
export type ChatMediaKind = 'movie' | 'tv' | 'unknown'
export type ChatResolution = '' | '720p' | '1080p' | '2160p'
export type ChatAudio = '' | 'dubbed' | 'dual'

export type ChatSuggestion = {
  title: string
  year: number
  kind: ChatMediaKind
}

export type ChatIntent = {
  action: ChatAction
  title: string
  aliases: string[]
  year: number
  kind: ChatMediaKind
  season: number
  episode: number
  resolution: ChatResolution
  audio: ChatAudio
  suggestions: ChatSuggestion[]
}

export type ChatPrevious = {
  action: ChatAction
  title: string
  year: number
  kind: ChatMediaKind
  season: number
  episode: number
  resolution: ChatResolution
  audio: ChatAudio
}

export async function interpretChat(
  message: string,
  previous: ChatPrevious | undefined,
  signal?: AbortSignal,
): Promise<ChatIntent> {
  const body = previous ? { message, previous } : { message }
  const { data } = await api.post<ChatIntent>('/chat/interpret', body, { signal })
  return data
}
