import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { TorrentInfo, isLocalHash } from '../../api/client'
import { castCommand, castDevices, castGet, castStart, castStop, type CastDevice, type CastSession } from '../../api/cast'
import { castError } from '../../lib/castError'
import { castSubtitle, type SubtitleChoice } from './castSubtitle'
import { trySaveResume } from './playerEffects'

export type CastPosition = { readonly position: number; readonly duration: number }

const POLL_MS = 2000

// usePolledSession keeps a session up to date until it ends.
function usePolledSession(session: CastSession | null, setSession: React.Dispatch<React.SetStateAction<CastSession | null>>) {
  const live = session && session.state !== 'ended' ? session.id : ''
  useEffect(() => {
    if (!live) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const next = await castGet(live)
        if (!stopped) setSession(next)
      } catch (e) {
        // Only "no such session" is an answer; a network failure is retried.
        const gone = (e as { response?: { status?: number } })?.response?.status === 404
        if (!stopped && gone) setSession(s => s && { ...s, state: 'ended', reason: 'lost' })
      }
      if (!stopped) timer = setTimeout(poll, POLL_MS)
    }
    timer = setTimeout(poll, POLL_MS)
    return () => { stopped = true; clearTimeout(timer) }
  }, [live, setSession])
}

// useCast is "play on a TV" as the player sees it. It lives with the player,
// not with the toolbar, so minimizing keeps it. The server owns the session:
// closing the tab leaves the TV playing, and reopening finds it again.
export function useCast({ info, selectedFile, videoRef, libraryEntryID, incognito, audioMode, subtitle }: {
  info: TorrentInfo | null
  selectedFile: number
  videoRef: React.RefObject<HTMLVideoElement | null>
  libraryEntryID: number | null
  incognito: boolean
  audioMode: boolean
  subtitle: SubtitleChoice
}) {
  const { t } = useTranslation()
  const [devices, setDevices] = useState<CastDevice[]>([])
  const [session, setSession] = useState<CastSession | null>(null)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const infoHash = info?.infoHash.toLowerCase() ?? ''
  const eligible = !!infoHash && !audioMode && !incognito && !isLocalHash(infoHash) && !!info?.files[selectedFile]?.isVideo
  const here = !!session && session.infoHash === infoHash && session.fileIndex === selectedFile
  const live = !!session && session.state !== 'ended'
  const { body: subtitleBody, fate: subtitleFate } = castSubtitle(subtitle)

  const refresh = useCallback(async () => {
    try {
      const list = await castDevices()
      setDevices(list)
      const mine = list.flatMap(d => d.session ?? [])
      setSession(s => s ?? mine.find(m => m.infoHash === infoHash && m.fileIndex === selectedFile) ?? mine[0] ?? null)
    } catch {
      setDevices([]) // the button hides; the player works without it
    }
  }, [infoHash, selectedFile])
  useEffect(() => {
    if (eligible) void refresh()
  }, [eligible, refresh])

  usePolledSession(session, setSession)

  // Where the viewer is, for everything that saves progress. Null means "the
  // video here tells".
  const positionRef = useRef<CastPosition | null>(null)
  const lastSave = useRef(0)
  useEffect(() => {
    positionRef.current = here && session.position > 0 ? { position: session.position, duration: session.duration } : null
    if (here) trySaveResume(session.position, incognito, libraryEntryID, lastSave, session.duration, selectedFile)
  }, [here, session, incognito, libraryEntryID, selectedFile])

  // One screen at a time: while the TV plays this file, the video here stays
  // paused. Once it ended, playing here takes over.
  useEffect(() => {
    const v = videoRef.current
    if (!v || !here) return
    if (live) v.pause()
    const onPlay = () => {
      if (live) v.pause()
      else setSession(null)
    }
    v.addEventListener('play', onPlay)
    return () => v.removeEventListener('play', onPlay)
  }, [here, live, videoRef])

  // Back from the TV: same position here, paused.
  const ended = here && !live
  useEffect(() => {
    const v = videoRef.current
    if (ended && v && session && session.reason !== 'finished' && session.position > 0) v.currentTime = session.position
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, when it ends
  }, [ended])

  const attempt = async (fn: () => Promise<void>) => {
    setPending(true)
    setError('')
    try {
      await fn()
    } catch (e) {
      setError(castError(e, t))
    } finally {
      setPending(false)
    }
  }

  const start = (deviceId: number) => attempt(async () => {
    const position = videoRef.current?.currentTime ?? 0
    lastSave.current = position
    setSession(await castStart({ deviceId, infoHash, fileIndex: selectedFile, position, ...subtitleBody }))
  })
  const command = (action: 'pause' | 'resume' | 'seek', position = 0) => attempt(async () => {
    if (session) await castCommand(session.id, action, Math.max(0, position))
  })
  const stop = () => attempt(async () => {
    if (session) await castStop(session.id)
  })
  const dismiss = () => { setSession(null); setError('') }

  return { available: eligible && devices.length > 0, devices, session, here, live, pending, error, subtitleFate, positionRef, refresh, start, command, stop, dismiss }
}

export type Cast = ReturnType<typeof useCast>
