import { useCallback, useEffect, useRef, useState } from 'react'
import { interpretChat, type ChatIntent, type ChatPrevious, type ChatSuggestion } from '../../api/chat'
import { searchTorrents, type SearchResult } from '../../api/client'
import { fetchManagerFilesPage } from '../downloads/manager/filesApi'
import {
  appendTurn,
  buildSearchQuery,
  classifyChatError,
  searchLibraryRoundRobin,
  toPreviousIntent,
  type ChatStage,
} from '../../lib/chat'
import {
  MAX_SUGGESTIONS,
  NOTICE_KEY,
  NOTICE_VERSION,
  applyChosenLibraryTitle,
  applyChosenTitle,
  isNoticeAccepted,
  partitionByChosenMovieYear,
  pickExactCandidate,
  resolveUserYear,
} from '../../lib/chatPick'
import {
  applySavedTurnQuery,
  canReuseTurnContext,
  executeSearchQueries,
  makeSavedTurnContext,
  yearOriginFromContext,
  type SavedTurnContext,
} from '../../lib/chatQueries'
import { load, save } from '../../lib/storage'
import type { ChatTurn, ResolvedTitle } from './types'
import { useChatCatalog } from './useChatCatalog'

type UseChatSessionOpts = {
  readonly sessionKey: string
  readonly incognito: boolean
  readonly canDownloads: boolean
  readonly canSearch: boolean
  readonly refreshAuthConfig: () => Promise<void>
}

type ErrorRetry = Pick<Extract<ChatTurn, { kind: 'error' }>, 'retryText' | 'retryPrevious' | 'retryIntent' | 'retryUserYear' | 'retryResolved'>
type RunContext = {
  readonly controller: AbortController
  readonly myClear: number
  readonly loadingId: number
  readonly stillValid: () => boolean
}
type ExecuteOpts = {
  readonly resolved?: ResolvedTitle
  readonly userYear?: number
  readonly keepSaved?: boolean
  readonly onResolved?: (next: ResolvedTitle) => void
}

type TurnMemory = {
  readonly previous?: ChatPrevious
  readonly saved: SavedTurnContext | null
}

const EMPTY_TURN_MEMORY: TurnMemory = { previous: undefined, saved: null }

function withoutLoading(turns: readonly ChatTurn[]): ChatTurn[] {
  return turns.filter((t) => !(t.role === 'assistant' && t.kind === 'loading'))
}

function isTrackableIntent(intent: ChatIntent): boolean {
  if (intent.action === 'library') return true
  if (intent.action === 'search') return Boolean(buildSearchQuery(intent))
  return intent.action === 'suggest' && intent.suggestions.length > 0
}

function intentFromSuggestion(
  action: 'library' | 'search',
  s: ChatSuggestion,
  originYear?: number,
): ChatIntent {
  const year = originYear !== undefined ? originYear : s.year
  return {
    action, title: s.title, aliases: [], year, kind: s.kind,
    season: 0, episode: 0, resolution: '', audio: '', suggestions: [],
  }
}

export function useChatSession({
  sessionKey,
  incognito,
  canDownloads,
  canSearch,
  refreshAuthConfig,
}: UseChatSessionOpts) {
  const [turns, setTurns] = useState<ChatTurn[]>([])
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [downloadTarget, setDownloadTarget] = useState<SearchResult | null>(null)
  const [storedNotice, setStoredNotice] = useState(() => isNoticeAccepted(load<unknown>(NOTICE_KEY, null)))
  const [incognitoNotice, setIncognitoNotice] = useState(false)

  const turnMemoryRef = useRef<TurnMemory>(EMPTY_TURN_MEMORY)
  const nextIdRef = useRef(1)
  const runIdRef = useRef(0)
  const clearVersionRef = useRef(0)
  const abortRef = useRef<AbortController | null>(null)

  const catalog = useChatCatalog({ sessionKey, canSearch, clearVersionRef, setTurns })

  const cancelInFlight = useCallback(() => {
    runIdRef.current += 1
    abortRef.current?.abort()
    abortRef.current = null
    catalog.abortSideCalls()
    catalog.expirePendingPick()
    setBusy(false)
    setTurns(withoutLoading)
  }, [catalog.abortSideCalls, catalog.expirePendingPick])

  const resetConversation = useCallback(() => {
    clearVersionRef.current += 1
    cancelInFlight()
    catalog.clearCatalogState()
    turnMemoryRef.current = EMPTY_TURN_MEMORY
    setTurns([])
    setDraft('')
    setDownloadTarget(null)
  }, [cancelInFlight, catalog.clearCatalogState])

  useEffect(() => {
    resetConversation()
    setIncognitoNotice(false)
  }, [sessionKey, resetConversation])

  useEffect(() => () => {
    clearVersionRef.current += 1
    runIdRef.current += 1
    abortRef.current?.abort()
    catalog.abortSideCalls()
  }, [catalog.abortSideCalls])

  const replaceLoading = useCallback((loadingId: number, next: ChatTurn) => {
    setTurns((prev) => prev.map((t) => (t.id === loadingId ? next : t)))
  }, [])

  const beginRun = useCallback((stage: ChatStage, userText?: string): RunContext => {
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

  const updatePreviousMemory = useCallback((intent: ChatIntent, keepSaved: boolean) => {
    if (!isTrackableIntent(intent)) return
    turnMemoryRef.current = {
      previous: toPreviousIntent(intent),
      saved: keepSaved ? turnMemoryRef.current.saved : null,
    }
  }, [])

  const commitTurnContext = useCallback((intent: ChatIntent, resolved: ResolvedTitle, userYear: number) => {
    const saved = makeSavedTurnContext(intent, resolved, userYear)
    let previous = turnMemoryRef.current.previous
    if (resolved.chosen) {
      const identity = applyChosenTitle(intent, resolved.chosen).intent
      if (isTrackableIntent(identity)) previous = toPreviousIntent(identity)
    }
    turnMemoryRef.current = { previous, saved }
  }, [])

  const runLibrary = useCallback(async (
    intent: ChatIntent,
    ctx: RunContext,
    resolved: ResolvedTitle,
    userYear = intent.year,
  ) => {
    if (!canDownloads) {
      replaceLoading(ctx.loadingId, {
        id: ctx.loadingId, role: 'assistant', kind: 'error', stage: 'library', error: { kind: 'forbidden' },
      })
      return
    }
    const baseIntent = userYear === intent.year ? intent : { ...intent, year: userYear }
    const effective = resolved.chosen ? applyChosenLibraryTitle(baseIntent, resolved.chosen) : baseIntent
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'library' })
    const found = await searchLibraryRoundRobin(effective, fetchManagerFilesPage, ctx.controller.signal)
    if (!ctx.stillValid()) return
    const checked = partitionByChosenMovieYear(found.items, found.maybe, effective, resolved.chosen, resolved.candidates)
    commitTurnContext(intent, resolved, userYear)
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'library', intent: effective,
      userYear,
      items: checked.items, maybe: checked.maybe, partial: found.partial,
      resolved: resolved.catalogUnchecked ? undefined : resolved,
      chosen: resolved.chosen, catalogUnchecked: resolved.catalogUnchecked,
    })
    if (resolved.chosen) catalog.loadImdbForTurn(ctx.loadingId, resolved.chosen, ctx.myClear)
  }, [canDownloads, catalog.loadImdbForTurn, commitTurnContext, replaceLoading])

  const runSearch = useCallback(async (
    intent: ChatIntent,
    ctx: RunContext,
    resolved: ResolvedTitle,
    userYear = intent.year,
  ) => {
    const requestIntent = userYear === intent.year ? intent : { ...intent, year: userYear }
    const applied = resolved.chosen ? applyChosenTitle(requestIntent, resolved.chosen) : { intent: requestIntent, extraAliases: [] }
    if (!buildSearchQuery(requestIntent)) {
      replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'unknown' })
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'search' })
    const out = await executeSearchQueries({
      requestIntent,
      appliedIntent: applied.intent,
      extraAliases: applied.extraAliases,
      chosen: resolved.chosen,
      candidates: resolved.candidates,
      search: (q, signal) => searchTorrents(q, ['all'], 'all', undefined, signal),
      signal: ctx.controller.signal,
      stillValid: ctx.stillValid,
    })
    if (!out || !ctx.stillValid()) return
    commitTurnContext(intent, resolved, userYear)
    replaceLoading(ctx.loadingId, {
      id: ctx.loadingId, role: 'assistant', kind: 'search', intent: applied.intent,
      query: out.primaryQuery, ranked: out.ranked, chosen: resolved.chosen,
      catalogUnchecked: resolved.catalogUnchecked, secondQuery: out.secondQuery,
      secondQueryFailed: out.secondQueryFailed, resultQueries: out.resultQueries,
    })
    if (resolved.chosen) catalog.loadImdbForTurn(ctx.loadingId, resolved.chosen, ctx.myClear)
  }, [catalog.loadImdbForTurn, commitTurnContext, replaceLoading])

  const resolveCatalog = useCallback(async (
    intent: ChatIntent,
    ctx: RunContext,
  ): Promise<ResolvedTitle | null> => {
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'loading', stage: 'catalog' })
    const looked = await catalog.lookupCatalog(intent, ctx.controller.signal)
    if (!ctx.stillValid()) return null
    if (looked.candidates.length === 0) {
      return { candidates: [], catalogUnchecked: looked.unchecked }
    }
    const exact = pickExactCandidate(intent, looked.candidates)
    if (!exact) {
      catalog.openPendingPick(ctx.loadingId, ctx.myClear, intent, looked.candidates)
      return null
    }
    return { chosen: exact, candidates: looked.candidates, catalogUnchecked: false }
  }, [catalog.lookupCatalog, catalog.openPendingPick, replaceLoading])

  const runWithCatalog = useCallback(async (
    intent: ChatIntent,
    ctx: RunContext,
    opts: ExecuteOpts = {},
  ) => {
    const resolved = opts.resolved ?? await resolveCatalog(intent, ctx)
    if (!resolved) return
    const userYear = opts.userYear ?? intent.year
    if (!resolved.catalogUnchecked) opts.onResolved?.(resolved)
    if (intent.action === 'library') {
      await runLibrary(intent, ctx, resolved, userYear)
      return
    }
    await runSearch(intent, ctx, resolved, userYear)
  }, [resolveCatalog, runLibrary, runSearch])

  const executeIntent = useCallback(async (
    intent: ChatIntent,
    ctx: RunContext,
    opts: ExecuteOpts = {},
  ) => {
    updatePreviousMemory(intent, Boolean(opts.keepSaved))
    if (intent.action === 'library' || intent.action === 'search') {
      await runWithCatalog(intent, ctx, opts)
      return
    }
    if (intent.action === 'suggest' && intent.suggestions.length > 0) {
      const initial = intent.suggestions.slice(0, MAX_SUGGESTIONS)
      const suggestionKeys = initial.map((_, idx) => `${ctx.loadingId}:${idx}`)
      const originYears = Object.fromEntries(initial.map((s, idx) => [suggestionKeys[idx], s.year]))
      replaceLoading(ctx.loadingId, {
        id: ctx.loadingId, role: 'assistant', kind: 'suggest', intent,
        suggestions: initial, suggestionKeys, originYears, posters: {},
      })
      catalog.enrichSuggestTurn(ctx.loadingId, initial, suggestionKeys, ctx.myClear)
      return
    }
    replaceLoading(ctx.loadingId, { id: ctx.loadingId, role: 'assistant', kind: 'unknown' })
  }, [catalog.enrichSuggestTurn, replaceLoading, runWithCatalog, updatePreviousMemory])

  const ask = useCallback(async (text: string, previous: ChatPrevious | undefined) => {
    const ctx = beginRun('interpreting', text)
    let stage: ChatStage = 'interpreting'
    let retry: ErrorRetry = { retryText: text, retryPrevious: previous }
    try {
      const intent = await interpretChat(text, previous, ctx.controller.signal)
      if (!ctx.stillValid()) return
      const saved = turnMemoryRef.current.saved
      const userYear = resolveUserYear(intent, yearOriginFromContext(saved), text)
      const reusable = (intent.action === 'library' || intent.action === 'search')
        && canReuseTurnContext(intent, userYear, saved)
        ? saved.resolved
        : undefined
      const reused = reusable && saved
        ? applySavedTurnQuery(intent, userYear, saved, text)
        : { intent, userYear }
      if (reused.intent.action === 'library' || reused.intent.action === 'search') {
        stage = reused.intent.action
        retry = { retryIntent: reused.intent, retryUserYear: reused.userYear, retryResolved: reusable }
      }
      await executeIntent(reused.intent, ctx, {
        resolved: reusable,
        userYear: reused.userYear,
        keepSaved: Boolean(reusable),
        onResolved: (resolved) => { retry = { ...retry, retryResolved: resolved } },
      })
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, stage, retry)
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const sendExample = useCallback((text: string) => ask(text, turnMemoryRef.current.previous), [ask])

  const sendDraft = useCallback(async () => {
    const text = draft.trim()
    if (!text) return
    setDraft('')
    await ask(text, turnMemoryRef.current.previous)
  }, [ask, draft])

  const runDirectAction = useCallback(async (
    intent: ChatIntent,
    label?: string,
    resolved?: ResolvedTitle,
    userYear = intent.year,
  ) => {
    const stage: ChatStage = intent.action === 'library' ? 'library' : 'search'
    const ctx = beginRun(stage, label)
    let retry: ErrorRetry = { retryIntent: intent, retryUserYear: userYear, retryResolved: resolved }
    try {
      await executeIntent(intent, ctx, {
        resolved,
        userYear,
        onResolved: (next) => { retry = { ...retry, retryResolved: next } },
      })
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, stage, retry)
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, executeIntent, finishRun, handleFailure])

  const choosePick = useCallback(async (turnId: number, choiceKey: string) => {
    const consumed = catalog.consumePendingPick(turnId, choiceKey)
    if (!consumed) return
    const stage: ChatStage = consumed.intent.action === 'library' ? 'library' : 'search'
    const ctx = beginRun(stage)
    catalog.beginFocusTurn(ctx.loadingId)
    const resolved = { chosen: consumed.chosen ?? undefined, candidates: consumed.candidates, catalogUnchecked: false }
    try {
      await runWithCatalog(consumed.intent, ctx, { resolved })
    } catch (err) {
      if (ctx.stillValid()) handleFailure(ctx.loadingId, err, stage, { retryIntent: consumed.intent, retryResolved: resolved })
    } finally {
      finishRun(ctx.controller)
    }
  }, [beginRun, catalog.beginFocusTurn, catalog.consumePendingPick, finishRun, handleFailure, runWithCatalog])

  const retryTurn = useCallback((turn: Extract<ChatTurn, { kind: 'error' }>) => {
    if (turn.retryIntent) {
      void runDirectAction(turn.retryIntent, undefined, turn.retryResolved, turn.retryUserYear)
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
    save(NOTICE_KEY, NOTICE_VERSION)
    setStoredNotice(true)
  }, [incognito])

  return {
    turns, draft, setDraft, busy,
    noticeAccepted: incognito ? incognitoNotice : storedNotice,
    acceptNotice, downloadTarget, setDownloadTarget,
    focusTurnId: catalog.focusTurnId, canFocusTurn: catalog.canFocusTurn, clearFocusTurn: catalog.clearFocusTurn,
    sendDraft, sendExample, runDirectAction, choosePick, cancelPick: catalog.cancelPendingPick,
    retryTurn, intentFromSuggestion,
    resetConversation, stop: cancelInFlight,
  }
}
