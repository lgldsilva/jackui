import { useCallback, useEffect, useRef, useState } from 'react'
import { interpretChat, type ChatIntent, type ChatPrevious, type ChatSuggestion } from '../../api/chat'
import { searchTorrents, type SearchResult } from '../../api/client'
import { tmdbMatch, type TmdbMatch } from '../../api/tmdb'
import { fetchManagerFilesPage } from '../downloads/manager/filesApi'
import {
  appendTurn,
  buildSearchQuery,
  classifyChatError,
  filterSearchResults,
  searchLibraryRoundRobin,
  toPreviousIntent,
} from '../../lib/chat'
import { load, save } from '../../lib/storage'
import type { ChatTurn } from './types'

const NOTICE_KEY = 'chat.noticeAccepted'

type UseChatSessionOpts = {
  readonly sessionKey: string
  readonly incognito: boolean
  readonly canDownloads: boolean
  readonly canPlay: boolean
  readonly refreshAuthConfig: () => Promise<void>
}

function intentFromSuggestion(action: 'library' | 'search', s: ChatSuggestion): ChatIntent {
  return {
    action,
    title: s.title,
    aliases: [],
    year: s.year,
    kind: s.kind,
    season: 0,
    episode: 0,
    resolution: '',
    audio: '',
    suggestions: [],
  }
}

export function useChatSession({
  sessionKey,
  incognito,
  canDownloads,
  canPlay,
  refreshAuthConfig,
}: UseChatSessionOpts) {
  const [turns, setTurns] = useState<ChatTurn[]>([])
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [downloadTarget, setDownloadTarget] = useState<SearchResult | null>(null)
  const [storedNotice, setStoredNotice] = useState(() => load<boolean>(NOTICE_KEY, false))
  const [incognitoNotice, setIncognitoNotice] = useState(false)

  const previousRef = useRef<ChatPrevious | undefined>(undefined)
  const nextIdRef = useRef(1)
  const runIdRef = useRef(0)
  const clearVersionRef = useRef(0)
  const abortRef = useRef<AbortController | null>(null)

  const cancelInFlight = useCallback(() => {
    runIdRef.current += 1
    abortRef.current?.abort()
    abortRef.current = null
    setBusy(false)
  }, [])

  const resetConversation = useCallback(() => {
    clearVersionRef.current += 1
    cancelInFlight()
    previousRef.current = undefined
    setTurns([])
    setDraft('')
    setDownloadTarget(null)
  }, [cancelInFlight])

  useEffect(() => {
    resetConversation()
    setIncognitoNotice(false)
  }, [sessionKey, resetConversation])

  useEffect(() => () => {
    clearVersionRef.current += 1
    runIdRef.current += 1
    abortRef.current?.abort()
  }, [])

  const replaceLoading = useCallback((loadingId: number, next: ChatTurn) => {
    setTurns((prev) => prev.map((t) => (t.id === loadingId ? next : t)))
  }, [])

  const beginRun = useCallback((stage: 'interpreting' | 'library' | 'search', userText?: string) => {
    cancelInFlight()
    const controller = new AbortController()
    abortRef.current = controller
    const myRun = runIdRef.current
    const myClear = clearVersionRef.current
    const loadingId = nextIdRef.current++
    setBusy(true)
    setTurns((prev) => {
      let next = [...prev]
      if (userText) {
        next = appendTurn(next, { id: nextIdRef.current++, role: 'user', text: userText })
      }
      return appendTurn(next, { id: loadingId, role: 'assistant', kind: 'loading', stage })
    })
    const stillValid = () => runIdRef.current === myRun && !controller.signal.aborted
    return { controller, myClear, loadingId, stillValid }
  }, [cancelInFlight])

  const finishRun = useCallback((myRun: AbortController) => {
    if (abortRef.current === myRun) {
      abortRef.current = null
      setBusy(false)
    }
  }, [])

  const handleFailure = useCallback((loadingId: number, err: unknown, retryText?: string) => {
    const info = classifyChatError(err)
    if (info.kind === 'canceled') {
      setTurns((prev) => prev.filter((t) => t.id !== loadingId))
      return
    }
    if (info.kind === 'not_found') {
      void refreshAuthConfig()
    }
    replaceLoading(loadingId, { id: loadingId, role: 'assistant', kind: 'error', error: info, retryText })
  }, [refreshAuthConfig, replaceLoading])

  const fetchPosters = useCallback((loadingId: number, suggestions: ChatSuggestion[], myClear: number) => {
    if (!canPlay) return
    for (const s of suggestions) {
      void tmdbMatch(s.title)
        .then((match: TmdbMatch | null) => {
          if (clearVersionRef.current !== myClear || !match) return
          setTurns((prev) => prev.map((t) => (
            t.id === loadingId && t.role === 'assistant' && t.kind === 'suggest'
              ? { ...t, posters: { ...t.posters, [s.title]: match } }
              : t
          )))
        })
        .catch(() => { /* TMDB failure keeps the title-only card */ })
    }
  }, [canPlay])

  const runLibrary = useCallback(async (
    intent: ChatIntent,
    ctx: ReturnType<typeof beginRun>,
  ) => {
    if (!canDownloads) {
      replaceLoading(ctx.loadingId, {
        id: ctx.loadingId, role: 'assistant', kind: 'error', error: { kind: 'forbidden' },
      })
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'library' })
    const found = await searchLibraryRoundRobin(intent, fetchManagerFilesPage, ctx.controller.signal)
    if (!ctx.stillValid()) return
    previousRef.current = toPreviousIntent(intent)
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'library', intent, items: found.items, partial: found.partial,
    })
  }, [canDownloads, replaceLoading])

  const runSearch = useCallback(async (
    intent: ChatIntent,
    ctx: ReturnType<typeof beginRun>,
  ) => {
    const query = buildSearchQuery(intent)
    if (!query) {
      replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'unknown' })
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'search' })
    const raw = await searchTorrents(query, ['all'], 'all', undefined, ctx.controller.signal)
    if (!ctx.stillValid()) return
    const filtered = filterSearchResults(raw, intent)
    previousRef.current = toPreviousIntent(intent)
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'search', intent, query,
      items: filtered.items, totalGroups: filtered.totalGroups, filterRelaxed: filtered.filterRelaxed,
    })
  }, [replaceLoading])

  const executeIntent = useCallback(async (
    intent: ChatIntent,
    ctx: ReturnType<typeof beginRun>,
  ) => {
    if (intent.action === 'library') {
      await runLibrary(intent, ctx)
      return
    }
    if (intent.action === 'search') {
      await runSearch(intent, ctx)
      return
    }
    if (intent.action === 'suggest' && intent.suggestions.length > 0) {
      previousRef.current = toPreviousIntent(intent)
      replaceLoading(ctx.loadingId, {
        id: ctx.loadingId, role: 'assistant', kind: 'suggest', intent,
        suggestions: intent.suggestions, posters: {},
      })
      fetchPosters(ctx.loadingId, intent.suggestions, ctx.myClear)
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'unknown' })
  }, [fetchPosters, replaceLoading, runLibrary, runSearch])

  const sendMessage = useCallback(async (rawText: string) => {
    const text = rawText.trim()
    if (!text) return
    setDraft('')
    const ctx = beginRun('interpreting', text)
    try {
      const intent = await interpretChat(text, previousRef.current, ctx.controller.signal)
      if (!ctx.stillValid()) return
      await executeIntent(intent, ctx)
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, text)
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const runDirectAction = useCallback(async (intent: ChatIntent, label: string) => {
    const stage = intent.action === 'library' ? 'library' : 'search'
    const ctx = beginRun(stage, label)
    try {
      await executeIntent(intent, ctx)
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err)
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const acceptNotice = useCallback(() => {
    if (incognito) {
      setIncognitoNotice(true)
      return
    }
    save(NOTICE_KEY, true)
    setStoredNotice(true)
  }, [incognito])

  const stop = useCallback(() => {
    cancelInFlight()
    setTurns((prev) => prev.filter((t) => !(t.role === 'assistant' && t.kind === 'loading')))
  }, [cancelInFlight])

  return {
    turns,
    draft,
    setDraft,
    busy,
    noticeAccepted: incognito ? incognitoNotice : storedNotice,
    acceptNotice,
    downloadTarget,
    setDownloadTarget,
    sendMessage,
    runDirectAction,
    intentFromSuggestion,
    resetConversation,
    stop,
  }
}
