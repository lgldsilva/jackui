import { useEffect, useLayoutEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import {
  checkSubtitle, isLocalHash, type CheckRequest, type SidecarSubtitle,
  type StreamProbe, type SubtitleCheck, type TorrentInfo,
} from '../../api/client'
import { isForcedSidecar } from '../../lib/sidecarEpisode'
import { effectiveSubtitle } from './effectiveSubtitle'
import { emptySubtitle, type SubtitleChoice } from './playerHooks'

type Options = {
  privatePlayback: boolean
  choice: SubtitleChoice
  setChoice: Dispatch<SetStateAction<SubtitleChoice>>
  selectedFile: number
  info: TorrentInfo | null
  sidecars: SidecarSubtitle[]
  probe?: StreamProbe | null
  originals: WeakMap<TextTrackCue, { start: number; end: number }>
}

export function rejectionCheck(reason?: string): SubtitleCheck | undefined {
  switch (reason) {
    case 'wrong_both': return { language: 'no', video: 'other' }
    case 'wrong_language': return { language: 'no', video: 'unknown' }
    case 'wrong_episode': return { language: 'unknown', video: 'other' }
  }
}

const maxBytes = 2 * 1024 * 1024

function timestamp(time: number) {
  return new Date(time * 1000).toISOString().slice(11, 23)
}

// A track load is the only source of extracted cues. Never fetch its URL again.
function loadedVtt(cues: TextTrackCueList, originals: Options['originals']) {
  const lines = ['WEBVTT']
  const encoder = new TextEncoder()
  let bytes = 6
  for (const cue of cues) {
    const original = originals.get(cue)
    const start = original?.start ?? cue.startTime
    const end = original?.end ?? cue.endTime
    const text = (cue as VTTCue).text
    if (!text || !(start >= 0 && end > start && end < 86400)) continue
    if (text.length > maxBytes) return ''
    const line = timestamp(start) + ' --> ' + timestamp(end) + '\n' + text
    bytes += 2 + encoder.encode(line).length
    if (bytes > maxBytes) return ''
    lines.push(line)
  }
  return lines.length > 1 ? lines.join('\n\n') : ''
}

function sidecarReady(opts: Options, index: number) {
  const sidecar = opts.sidecars.find(s => s.index === index)
  if (!sidecar || !['srt', 'vtt'].includes(sidecar.format) || sidecar.size <= 0 || sidecar.size > maxBytes) return
  if (opts.info && isLocalHash(opts.info.infoHash)) return sidecar
  const file = opts.info?.files.find(f => f.index === index)
  if (file && file.size === sidecar.size && file.downloaded >= file.size) return sidecar
}

function withForced<T extends object>(request: T, forced?: boolean): T & { forced?: boolean } {
  return forced ? { ...request, forced: true } : request
}

function requestFor(choice: SubtitleChoice, cues: TextTrackCueList | undefined, source: {
  video: string; duration?: number; language?: string; fileName?: string; forced?: boolean
}, originals: Options['originals']): CheckRequest | null {
  if (choice.autoSub) {
    return withForced({ ...source, id: choice.autoSub.id, language: choice.autoSub.language }, choice.autoSub.forced)
  }
  if (!cues) return null
  if (choice.subActive) {
    const { language, fileName, release, season, episode, forced } = choice.picked ?? {}
    return withForced({ ...source, id: choice.subActive, language, fileName, release, season, episode }, forced)
  }
  const text = loadedVtt(cues, originals)
  return text ? { ...source, text } : null
}

function discover(prev: SubtitleChoice, kind: 'embedded' | 'sidecar', index: number) {
  if (prev.manual) return prev
  const track = kind === 'embedded' ? { embeddedSub: index } : { sidecarIdx: index }
  if (effectiveSubtitle({ ...prev, ...track })?.kind !== kind) return prev
  return { ...prev, ...emptySubtitle, check: undefined, ...track }
}

function afterRejection(choice: SubtitleChoice, check: SubtitleCheck, embeddedSub: number | null): SubtitleChoice {
  return {
    ...emptySubtitle, key: choice.key, subOffset: 0, manual: false, autoSettled: true,
    embeddedSub, check: embeddedSub === null ? check : undefined,
  }
}

function checkSource(opts: Options) {
  const { choice, info, probe } = opts
  const sub = effectiveSubtitle(choice)
  const sidecar = sub?.kind === 'sidecar' ? sidecarReady(opts, sub.id) : undefined
  const track = probe?.subtitles.find(s => s.index === choice.embeddedSub)
  const video = info?.files.find(f => f.index === opts.selectedFile)?.path.split(/[\\/]/).pop()
  const duration = probe?.durationSec
  const language = sidecar?.language ?? track?.language
  const fileName = sidecar?.path.split(/[\\/]/).pop() ?? track?.title
  const forced = sidecar ? isForcedSidecar(sidecar.path) : track?.forced
  const ready = sub?.kind !== 'sidecar' || !!sidecar
  return { sub, ready, video, duration, language, fileName, forced }
}

export function useSubtitleCheck(opts: Options) {
  const { choice, setChoice, originals, privatePlayback } = opts
  const [loaded, setLoaded] = useState<{ choice: SubtitleChoice; cues: TextTrackCueList }>()
  const [answer, setAnswer] = useState<{ choice: SubtitleChoice; check: SubtitleCheck }>()
  const { sub, ready, video, duration, language, fileName, forced } = checkSource(opts)
  // A probe can finish while the higher-priority sidecar is still being checked.
  const embedded = useRef<number | null>(null)
  useLayoutEffect(() => { embedded.current = null }, [choice.key])
  const cues = loaded?.choice === choice ? loaded.cues : undefined
  useEffect(() => {
    if (privatePlayback || !video || !ready) return
    const source = withForced({ video, duration, language, fileName }, forced)
    const request = requestFor(choice, cues, source, originals)
    if (!request) return
    const controller = new AbortController()
    checkSubtitle(request, controller.signal).then(check => {
      if (controller.signal.aborted) return
      if (choice.manual || (check.language !== 'no' && check.video !== 'other')) {
        setAnswer({ choice, check })
        return
      }
      const fallback = choice.sidecarIdx !== null ? embedded.current : null
      embedded.current = null
      setChoice(prev => prev !== choice ? prev : afterRejection(choice, check, fallback))
    }).catch(() => { /* Playback does not depend on verification. */ })
    return () => controller.abort()
  }, [privatePlayback, choice, cues, ready, video, duration, language, fileName, forced, originals, setChoice])
  return {
    onDiscover: (kind: 'embedded' | 'sidecar', index: number) => {
      if (kind === 'embedded') embedded.current = index
      setChoice(prev => discover(prev, kind, index))
    },
    subtitleCheck: answer?.choice === choice ? answer.check : choice.check ?? null,
    subtitleLoaded: (cues: TextTrackCueList | null) => {
      if (!privatePlayback && cues && sub && sub.kind !== 'custom' && !choice.autoSub) setLoaded({ choice, cues })
    },
  }
}
