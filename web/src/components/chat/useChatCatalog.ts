import { useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import type { ChatIntent, ChatSuggestion } from '../../api/chat'
import { tmdbTitleImdbId, tmdbTitles, type TmdbMatch } from '../../api/tmdb'
import { isAbortError } from '../../lib/chat'
import {
  MAX_PICK_CARDS,
  candidateKey,
  enrichSuggestions,
  isValidImdbId,
  toTitlesRequest,
} from '../../lib/chatPick'
import type { ChatTurn } from './types'

type PendingPick = {
  readonly turnId: number
  readonly sessionKey: string
  readonly clearVersion: number
  readonly intent: ChatIntent
  readonly candidates: readonly TmdbMatch[]
  consumed: boolean
}

export type ConsumedPick = {
  readonly intent: ChatIntent
  readonly candidates: readonly TmdbMatch[]
  readonly chosen: TmdbMatch | null
}

export type CatalogLookup = {
  readonly candidates: readonly TmdbMatch[]
  readonly unchecked: boolean
}

type UseChatCatalogOpts = {
  readonly sessionKey: string
  readonly canSearch: boolean
  readonly clearVersionRef: { readonly current: number }
  readonly setTurns: Dispatch<SetStateAction<ChatTurn[]>>
}

function expireOpenPicks(turns: ChatTurn[]): ChatTurn[] {
  if (!turns.some((t) => t.role === 'assistant' && t.kind === 'pick' && t.status === 'open')) {
    return turns
  }
  return turns.map((t) => (
    t.role === 'assistant' && t.kind === 'pick' && t.status === 'open'
      ? { ...t, status: 'expired' as const }
      : t
  ))
}

export function useChatCatalog({
  sessionKey,
  canSearch,
  clearVersionRef,
  setTurns,
}: UseChatCatalogOpts) {
  const [focusTurnId, setFocusTurnId] = useState<number | null>(null)
  const pendingPickRef = useRef<PendingPick | null>(null)
  const sessionKeyRef = useRef(sessionKey)
  const sideAbortsRef = useRef<Set<AbortController>>(new Set())
  const focusOriginRef = useRef<Element | null>(null)
  const focusMovedRef = useRef(false)

  useEffect(() => {
    sessionKeyRef.current = sessionKey
  }, [sessionKey])

  useEffect(() => {
    if (focusTurnId === null || typeof document === 'undefined') return
    const onFocusIn = (e: FocusEvent) => {
      if (e.target !== focusOriginRef.current) focusMovedRef.current = true
    }
    document.addEventListener('focusin', onFocusIn)
    return () => document.removeEventListener('focusin', onFocusIn)
  }, [focusTurnId])

  const abortSideCalls = useCallback(() => {
    for (const ac of sideAbortsRef.current) ac.abort()
    sideAbortsRef.current.clear()
  }, [])

  const trackSideCall = useCallback(() => {
    const ac = new AbortController()
    sideAbortsRef.current.add(ac)
    return {
      signal: ac.signal,
      done: () => { sideAbortsRef.current.delete(ac) },
    }
  }, [])

  const expirePendingPick = useCallback(() => {
    if (pendingPickRef.current) {
      pendingPickRef.current.consumed = true
      pendingPickRef.current = null
    }
    setTurns(expireOpenPicks)
  }, [setTurns])

  const clearCatalogState = useCallback(() => {
    abortSideCalls()
    expirePendingPick()
    focusOriginRef.current = null
    focusMovedRef.current = false
    setFocusTurnId(null)
  }, [abortSideCalls, expirePendingPick])

  const openPendingPick = useCallback((
    turnId: number,
    clearVersion: number,
    intent: ChatIntent,
    candidates: readonly TmdbMatch[],
  ) => {
    pendingPickRef.current = {
      turnId,
      sessionKey: sessionKeyRef.current,
      clearVersion,
      intent,
      candidates,
      consumed: false,
    }
    setTurns((prev) => prev.map((t) => (
      t.id === turnId
        ? {
            id: turnId,
            role: 'assistant',
            kind: 'pick',
            intent,
            shown: candidates.slice(0, MAX_PICK_CARDS),
            status: 'open',
          }
        : t
    )))
  }, [setTurns])

  const consumePendingPick = useCallback((turnId: number, choiceKey: string): ConsumedPick | null => {
    const pending = pendingPickRef.current
    if (!pending || pending.consumed) return null
    if (
      pending.turnId !== turnId
      || pending.sessionKey !== sessionKeyRef.current
      || pending.clearVersion !== clearVersionRef.current
    ) {
      return null
    }
    pending.consumed = true
    pendingPickRef.current = null
    const chosen = choiceKey === 'raw'
      ? null
      : pending.candidates.find((c) => candidateKey(c) === choiceKey) ?? null
    setTurns((prev) => prev.map((t) => (
      t.id === turnId && t.role === 'assistant' && t.kind === 'pick'
        ? { ...t, status: 'chosen', chosenKey: choiceKey }
        : t
    )))
    return { intent: pending.intent, candidates: pending.candidates, chosen }
  }, [clearVersionRef, setTurns])

  const cancelPendingPick = useCallback((turnId: number): boolean => {
    const pending = pendingPickRef.current
    if (!pending || pending.consumed) return false
    if (
      pending.turnId !== turnId
      || pending.sessionKey !== sessionKeyRef.current
      || pending.clearVersion !== clearVersionRef.current
    ) {
      return false
    }
    pending.consumed = true
    pendingPickRef.current = null
    setTurns((prev) => prev.map((t) => (
      t.id === turnId && t.role === 'assistant' && t.kind === 'pick' && t.status === 'open'
        ? { ...t, status: 'canceled' }
        : t
    )))
    return true
  }, [clearVersionRef, setTurns])

  const lookupCatalog = useCallback(async (intent: ChatIntent, signal: AbortSignal): Promise<CatalogLookup> => {
    if (!canSearch) return { candidates: [], unchecked: true }
    try {
      const candidates = await tmdbTitles(toTitlesRequest(intent), signal)
      return { candidates, unchecked: candidates.length === 0 }
    } catch (err) {
      if (isAbortError(err)) throw err
      return { candidates: [], unchecked: true }
    }
  }, [canSearch])

  const loadImdbForTurn = useCallback((turnId: number, chosen: TmdbMatch, clearVersion: number) => {
    if (!canSearch) return
    const mySession = sessionKeyRef.current
    const side = trackSideCall()
    const valid = () => (
      clearVersionRef.current === clearVersion
      && sessionKeyRef.current === mySession
      && !side.signal.aborted
    )
    void tmdbTitleImdbId(chosen.kind, chosen.tmdbId, side.signal)
      .then((imdbId) => {
        if (!valid() || !isValidImdbId(imdbId)) return
        setTurns((prev) => prev.map((t) => (
          t.id === turnId && t.role === 'assistant' && (t.kind === 'library' || t.kind === 'search')
            ? { ...t, imdbId }
            : t
        )))
      })
      .catch(() => { /* IMDb link is optional; omit on error */ })
      .finally(side.done)
  }, [canSearch, clearVersionRef, setTurns, trackSideCall])

  const enrichSuggestTurn = useCallback((
    turnId: number,
    suggestions: readonly ChatSuggestion[],
    suggestionKeys: readonly string[],
    clearVersion: number,
  ) => {
    if (!canSearch) {
      setTurns((prev) => prev.map((t) => (
        t.id === turnId && t.role === 'assistant' && t.kind === 'suggest'
          ? { ...t, catalogUnchecked: true }
          : t
      )))
      return
    }
    const mySession = sessionKeyRef.current
    const side = trackSideCall()
    const valid = () => (
      clearVersionRef.current === clearVersion
      && sessionKeyRef.current === mySession
      && !side.signal.aborted
    )
    void enrichSuggestions(suggestions, tmdbTitles, side.signal, suggestionKeys)
      .then((out) => {
        if (!valid()) return
        setTurns((prev) => prev.map((t) => (
          t.id === turnId && t.role === 'assistant' && t.kind === 'suggest'
            ? {
                ...t,
                suggestions: out.suggestions,
                suggestionKeys: out.keys,
                originYears: out.originYears,
                posters: out.matches,
                catalogUnchecked: out.unchecked,
                catalogFilteredEmpty: out.filteredEmpty,
              }
            : t
        )))
      })
      .catch(() => {
        if (!valid()) return
        setTurns((prev) => prev.map((t) => (
          t.id === turnId && t.role === 'assistant' && t.kind === 'suggest'
            ? { ...t, catalogUnchecked: true }
            : t
        )))
      })
      .finally(side.done)
  }, [canSearch, clearVersionRef, setTurns, trackSideCall])

  const beginFocusTurn = useCallback((turnId: number) => {
    focusOriginRef.current = typeof document !== 'undefined' ? document.activeElement : null
    focusMovedRef.current = false
    setFocusTurnId(turnId)
  }, [])

  const canFocusTurn = useCallback((): boolean => {
    if (focusMovedRef.current || typeof document === 'undefined') return false
    const active = document.activeElement
    if (!active || active === document.body || active === document.documentElement) return true
    return active === focusOriginRef.current && Boolean((active as HTMLButtonElement).disabled)
  }, [])

  const clearFocusTurn = useCallback(() => {
    focusOriginRef.current = null
    focusMovedRef.current = false
    setFocusTurnId(null)
  }, [])

  return {
    focusTurnId,
    beginFocusTurn,
    canFocusTurn,
    clearFocusTurn,
    abortSideCalls,
    expirePendingPick,
    clearCatalogState,
    openPendingPick,
    consumePendingPick,
    cancelPendingPick,
    lookupCatalog,
    loadImdbForTurn,
    enrichSuggestTurn,
  }
}
