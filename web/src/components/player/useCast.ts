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
export function useCast({ info, selectedFile, videoRef, libraryEntryID, privatePlayback, audioMode, subtitle, getPlayhead, resumePosition, onStart, onReturn }: {
  info: TorrentInfo | null
  selectedFile: number
  videoRef: React.RefObject<HTMLVideoElement | null>
  libraryEntryID: number | null
  privatePlayback: boolean
  audioMode: boolean
  subtitle: SubtitleChoice
  /** Last known position here, which survives a <video> that failed. */
  getPlayhead: () => number
  /** Saved position of the file the player opened with. */
  resumePosition: number | null
  onStart: () => void
  /** The TV is done with this file: where to go on from, null after its end. */
  onReturn: (position: number | null) => void
}) {
  const { t } = useTranslation()
  const [devices, setDevices] = useState<CastDevice[]>([])
  const [session, setSession] = useState<CastSession | null>(null)
  const [dismissed, setDismissed] = useState('') // id of the session whose notice was closed
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const infoHash = info?.infoHash.toLowerCase() ?? ''
  const eligible = !!infoHash && !audioMode && !privatePlayback && !isLocalHash(infoHash) && !!info?.files[selectedFile]?.isVideo
  const here = !!session && session.infoHash === infoHash && session.fileIndex === selectedFile
  const live = !!session && session.state !== 'ended'
  const { body: subtitleBody, fate: subtitleFate } = castSubtitle(subtitle)
  const subtitleOffsetMs = subtitleFate === 'sent' ? (subtitleBody.subtitleOffsetMs ?? 0) : 0

  const refresh = useCallback(async () => {
    try {
      const list = await castDevices()
      setDevices(list)
      const mine = list.flatMap(d => (d.mine && d.session) || [])
      setSession(s => (s && s.state !== 'ended' ? s : null) ?? mine.find(m => m.infoHash === infoHash && m.fileIndex === selectedFile) ?? mine[0] ?? s)
    } catch {
      setDevices([]) // the button hides; the player works without it
    }
  }, [infoHash, selectedFile])
  useEffect(() => {
    if (eligible) void refresh()
  }, [eligible, refresh])

  usePolledSession(session, setSession)

  // The saved position belongs to the file open when it was read, not to
  // whichever episode is picked later.
  const resume = useRef({ position: 0, file: -1 })
  useEffect(() => {
    resume.current = { position: resumePosition ?? 0, file: selectedFile }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a file switch must not re-home it
  }, [resumePosition])

  // Where the viewer is, for everything that saves progress. Null means "the
  // video here tells".
  const positionRef = useRef<CastPosition | null>(null)
  const lastSave = useRef(0)
  useEffect(() => {
    positionRef.current = here && session.position > 0 ? { position: session.position, duration: session.duration } : null
    if (here && session.state !== 'starting') trySaveResume(session.position, privatePlayback, libraryEntryID, lastSave, session.duration, selectedFile)
  }, [here, session, privatePlayback, libraryEntryID, selectedFile])

  const placed = useRef<HTMLVideoElement | null>(null)
  // One screen at a time: while the TV plays this file, the video here stays
  // paused. Once it ended, playing here takes over.
  useEffect(() => {
    if (!here) return
    if (live) videoRef.current?.pause()
    // On the document (capture): the <video> is replaced after an error.
    const onPlay = (e: Event) => {
      const v = videoRef.current
      if (!v || e.target !== v) return
      if (live) {
        v.pause()
        return
      }
      // A <video> mounted after the TV ended starts at zero. One that was
      // already moved is where the viewer put it, the beginning included.
      if (placed.current !== v && v.currentTime < 1 && resumePosition) v.currentTime = resumePosition
      setSession(null)
    }
    document.addEventListener('play', onPlay, true)
    return () => document.removeEventListener('play', onPlay, true)
  }, [here, live, videoRef, resumePosition])

  // Back from the TV: same position here, paused.
  const ended = here && !live
  useEffect(() => {
    if (!ended || !session || session.position <= 0) return
    if (session.reason === 'finished') {
      onReturn(null)
      return
    }
    // Also to the player's own state: there may be no <video> (it failed here,
    // which is when people turn to the TV).
    onReturn(session.position)
    placed.current = videoRef.current
    if (videoRef.current) videoRef.current.currentTime = session.position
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
    const saved = resume.current.file === selectedFile ? resume.current.position : 0
    const again = ended && session?.reason === 'finished' // seen to the end: from the beginning
    const position = again ? 0 : [videoRef.current?.currentTime ?? 0, getPlayhead(), saved].find(p => p > 1) ?? 0
    const started = await castStart({ deviceId, infoHash, fileIndex: selectedFile, position, ...subtitleBody })
    lastSave.current = position
    setSession(started)
    onStart()
  })
  const command = (action: 'pause' | 'resume' | 'seek', position = 0) => attempt(async () => {
    if (session) await castCommand(session.id, action, Math.max(0, position))
  })
  const stop = () => attempt(async () => {
    if (session) await castStop(session.id)
  })
  // Somebody else's session (administrators only).
  const stopOther = (id: string) => attempt(async () => {
    await castStop(id)
    await refresh()
  })
  // Only the notice goes: the TV's last position still counts until the video
  // here plays again.
  const dismiss = () => { setDismissed(session?.id ?? ''); setError('') }

  return { available: eligible && devices.length > 0, devices, session: !live && session?.id === dismissed ? null : session, here, live, pending, error, subtitleFate, subtitleOffsetMs, positionRef, refresh, start, command, stop, stopOther, dismiss }
}

export type Cast = ReturnType<typeof useCast>
