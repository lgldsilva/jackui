import { useEffect, useRef, useState } from 'react'
import type { SearchResult } from '../../api/client'
import { clearIncognitoData, isIncognito, useIncognito } from '../../lib/incognito'

/** Tells the title that is playing from the next one. */
export const playbackKey = (r: SearchResult | null | undefined) =>
  r ? (r.infoHash?.toLowerCase() || r.magnetUri || r.link || r.title) : null

/** On since `on` was first true for this key, until the key changes. */
function useSticky(key: string | null, on: boolean): boolean {
  const [held, setHeld] = useState<string | null>(null)
  const isOn = key !== null && (on || held === key)
  const next = isOn ? key : null
  if (next !== held) setHeld(next)
  return isOn
}

/** The music player goes on playing the outgoing title while the next one loads: that
 * one is still private, although the title being opened is not. */
export function useHeldPrivacy(playing: string | undefined, isPrivate: boolean): boolean {
  return useSticky(playing?.toLowerCase() || null, isPrivate) || isPrivate
}

/**
 * Is what plays now private? It is from the moment it plays in incognito until the
 * title is opened again, whatever the incognito switch says meanwhile: turning it off,
 * here or in another tab, does not make what was watched public. Held by
 * PlayerProvider, the only one that sees a playback from its opening to its close (the
 * modal remounts between Cinema and Music). Whatever records the title, its position
 * or something derived from them asks this, never the switch.
 */
export function usePrivatePlayback(key: string | null): boolean {
  const [incognito] = useIncognito()
  const isPrivate = useSticky(key, incognito)
  const next = isPrivate ? key : null

  // What it recorded after incognito was turned off is marked private, but nothing is
  // left to remove it: turning it off already did, and the heartbeat has stopped.
  const last = useRef<string | null>(null)
  useEffect(() => {
    if (last.current && last.current !== next && !isIncognito()) clearIncognitoData().catch(() => {})
    last.current = next
  }, [next])
  return isPrivate
}
