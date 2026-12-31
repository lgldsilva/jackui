import { useCallback, useEffect, useRef, useState } from 'react'
import { interpretChat, type ChatIntent, type ChatPrevious, type ChatSuggestion } from '../../api/chat'
import { searchTorrents, type SearchResult } from '../../api/client'
import { tmdbMatch, type TmdbMatch } from '../../api/tmdb'
import { fetchManagerFilesPage } from '../downloads/manager/filesApi'
import {
  appendTurn,
  buildSearchQuery,
  classifyChatError,
  searchLibraryRoundRobin,
  toPreviousIntent,
  type ChatStage,
} from '../../lib/chat'
import { rankSearchResults } from '../../lib/chatRank'
import { load, save } from '../../lib/storage'
import { posterKey, type ChatTurn } from './types'

const NOTICE_KEY = 'chat.noticeAccepted'

type UseChatSessionOpts = {
  readonly sessionKey: string
  readonly incognito: boolean
  readonly canDownloads: boolean
  readonly canPlay: boolean
  readonly refreshAuthConfig: () => Promise<void>
}

type ErrorRetry = Pick<Extract<ChatTurn, { kind: 'error' }>, 'retryText' | 'retryPrevious' | 'retryIntent'>

function withoutLoading(turns: readonly ChatTurn[]): ChatTurn[] {
  return turns.filter((t) => !(t.role === 'assistant' && t.kind === 'loading'))
}

function isTrackableIntent(intent: ChatIntent): boolean {
  if (intent.action === 'library') return true
  if (intent.action === 'search') return Boolean(buildSearchQuery(intent))
  return intent.action === 'suggest' && intent.suggestions.length > 0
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
    setTurns(withoutLoading)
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

  const beginRun = useCallback((stage: ChatStage, userText?: string) => {
    cancelInFlight()
    const controller = new AbortController()
    abortRef.current = controller
    const myRun = runIdRef.current
    const myClear = clearVersionRef.current
    const loadingId = nextIdRef.current++
    setBusy(true)
    setTurns((prev) => {
      let next = withoutLoading(prev)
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

  const handleFailure = useCallback((loadingId: number, err: unknown, stage: ChatStage, retry?: ErrorRetry) => {
    const info = classifyChatError(err)
    if (info.kind === 'canceled') {
      setTurns((prev) => prev.filter((t) => t.id !== loadingId))
      return
    }
    if (info.kind === 'not_found' && stage === 'interpreting') void refreshAuthConfig()
    replaceLoading(loadingId, {
      id: loadingId, role: 'assistant', kind: 'error', error: info, stage, ...retry,
    })
  }, [refreshAuthConfig, replaceLoading])

  const fetchPosters = useCallback((loadingId: number, suggestions: ChatSuggestion[], myClear: number) => {
    if (!canPlay) return
    for (const s of suggestions) {
      void tmdbMatch(posterKey(s))
        .then((match: TmdbMatch | null) => {
          if (clearVersionRef.current !== myClear || !match) return
          setTurns((prev) => prev.map((t) => (
            t.id === loadingId && t.role === 'assistant' && t.kind === 'suggest'
              ? { ...t, posters: { ...t.posters, [posterKey(s)]: match } }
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
        id: ctx.loadingId, role: 'assistant', kind: 'error', stage: 'library', error: { kind: 'forbidden' },
      })
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'library' })
    const found = await searchLibraryRoundRobin(intent, fetchManagerFilesPage, ctx.controller.signal)
    if (!ctx.stillValid()) return
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'library', intent, items: found.items, maybe: found.maybe, partial: found.partial,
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
    // Each release is judged before grouping by infoHash, so no member's evidence is lost.
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'search', intent, query, ranked: rankSearchResults(raw, intent),
    })
  }, [replaceLoading])

  const executeIntent = useCallback(async (
    intent: ChatIntent,
    ctx: ReturnType<typeof beginRun>,
  ) => {
    if (isTrackableIntent(intent)) previousRef.current = toPreviousIntent(intent)
    if (intent.action === 'library') {
      await runLibrary(intent, ctx)
      return
    }
    if (intent.action === 'search') {
      await runSearch(intent, ctx)
      return
    }
    if (intent.action === 'suggest' && intent.suggestions.length > 0) {
      replaceLoading(ctx.loadingId, {
        id: ctx.loadingId, role: 'assistant', kind: 'suggest', intent,
        suggestions: intent.suggestions, posters: {},
      })
      fetchPosters(ctx.loadingId, intent.suggestions, ctx.myClear)
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'unknown' })
  }, [fetchPosters, replaceLoading, runLibrary, runSearch])

  // A retried question keeps the context it was first asked in.
  const ask = useCallback(async (text: string, previous: typeof previousRef.current) => {
    const ctx = beginRun('interpreting', text)
    let stage: ChatStage = 'interpreting'
    let retry: ErrorRetry = { retryText: text, retryPrevious: previous }
    try {
      const intent = await interpretChat(text, previous, ctx.controller.signal)
      if (!ctx.stillValid()) return
      if (intent.action === 'library' || intent.action === 'search') {
        stage = intent.action
        retry = { retryIntent: intent }
      }
      await executeIntent(intent, ctx)
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, stage, retry)
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const sendExample = useCallback((text: string) => ask(text, previousRef.current), [ask])

  const sendDraft = useCallback(async () => {
    const text = draft.trim()
    if (!text) return
    setDraft('')
    await ask(text, previousRef.current)
  }, [ask, draft])

  const runDirectAction = useCallback(async (intent: ChatIntent, label?: string) => {
    const stage: ChatStage = intent.action === 'library' ? 'library' : 'search'
    const ctx = beginRun(stage, label)
    try {
      await executeIntent(intent, ctx)
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, stage, { retryIntent: intent })
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const retryTurn = useCallback((turn: Extract<ChatTurn, { kind: 'error' }>) => {
    if (turn.retryIntent) {
      void runDirectAction(turn.retryIntent)
      return
    }
    if (turn.retryText) {
      void ask(turn.retryText, turn.retryPrevious)
    }
  }, [ask, runDirectAction])

  const acceptNotice = useCallback(() => {
    if (incognito) {
      setIncognitoNotice(true)
      return
    }
    save(NOTICE_KEY, true)
    setStoredNotice(true)
  }, [incognito])

  return {
    turns, draft, setDraft, busy,
    noticeAccepted: incognito ? incognitoNotice : storedNotice,
    acceptNotice, downloadTarget, setDownloadTarget,
    sendDraft, sendExample, runDirectAction, retryTurn, intentFromSuggestion,
    resetConversation, stop: cancelInFlight,
  }
}
