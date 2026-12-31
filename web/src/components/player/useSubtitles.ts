import { Dispatch, RefObject, SetStateAction, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Subtitle,
  SidecarSubtitle,
  StreamProbe,
  SearchResult,
  TorrentInfo,
  subtitlesSearch,
  subtitlesAuto,
  streamSidecarURL,
  isLocalHash,
  localSubtrackBlobURL,
} from '../../api/client'
import { getSubtitleLabel } from './playerFormat'
import { useSubtitleOffset, useTrackProbe, useSubtitleChoicePersist, useSubtitleAutoFetch, emptySubtitle } from './playerHooks'
import { effectiveSubtitle } from './effectiveSubtitle'
import { rejectionCheck, useSubtitleCheck } from './useSubtitleCheck'
import { useToast } from '../Toast'

type UseSubtitlesOpts = {
  readonly probe?: StreamProbe | null
  readonly videoError?: boolean
  readonly videoRef: RefObject<HTMLVideoElement>
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly serverReady: boolean
  readonly result: SearchResult | null
  readonly mediaToken: string
  // probe (ffprobe: audio + subtitle tracks) stays owned by PlayerModal because
  // it also drives audio auto-transcode + the HEVC backstop; useTrackProbe (run
  // here) populates it via this setter alongside the subtitle auto-pick.
  readonly setProbe: Dispatch<SetStateAction<StreamProbe | null>>
  // settings.auto_fetch (GET /api/settings/subtitles), threaded by PlayerModal.
  // A failed settings load lands here as false — fail closed, because calling
  // the status endpoint KICKS the fetch server-side.
  readonly autoFetchEnabled: boolean
}

// Keep only what a restored manual selection needs to be checked again.
function subtitleMetadata({ language, fileName, release, season, episode, forced }: Subtitle) {
  return forced
    ? { language, fileName, release, season, episode, forced }
    : { language, fileName, release, season, episode }
}

export function useSubtitles(opts: UseSubtitlesOpts) {
  const { videoRef, info, selectedFile, serverReady, result, mediaToken, setProbe, autoFetchEnabled } = opts
  const { t } = useTranslation()
  const { notify } = useToast()

  const [subOpen, setSubOpen] = useState(false)
  const [subResults, setSubResults] = useState<Subtitle[]>([])
  const [subLoading, setSubLoading] = useState(false)
  const [subError, setSubError] = useState('')
  const [choice, setChoice] = useSubtitleChoicePersist(info, selectedFile)
  const { subActive, embeddedSub, sidecarIdx, subOffset, autoSub, customSubURL, customSubName } = choice
  const [searchSource, setSearchSource] = useState<'hash' | 'title' | null>(null)
  const sub = effectiveSubtitle(choice)
  const autoSource = sub?.kind === 'embedded' ? 'embedded' as const : sub?.kind === 'sidecar' ? null : searchSource
  // Blob URL of a LOCAL embedded sub fetched with retry — the server extracts
  // large rclone files in the background (503 until ready), so a <track src>
  // pointing straight at the endpoint would 502/hang. '' until extracted.
  const [localEmbeddedVttURL, setLocalEmbeddedVttURL] = useState('')
  // Sidecar subtitle files (separate .srt/.vtt inside the torrent)
  const [sidecars, setSidecars] = useState<SidecarSubtitle[]>([])
  const [autoFailed, setAutoFailed] = useState(false)

  const searchVersion = useRef(0)
  const uploadVersion = useRef(0)
  const invalidateRequests = () => {
    searchVersion.current++
    uploadVersion.current++
  }
  const clearSearch = () => {
    setSubResults([])
    setSubLoading(false)
    setSubError('')
    setSearchSource(null)
  }
  // Use the same torrent/file identity as restoration, even on a direct
  // prop change. Invalidate on exit so A → B → A never revives A's work.
  useLayoutEffect(() => {
    clearSearch()
    setSubOpen(false)
    return invalidateRequests
  }, [choice.key])

  const select = (source: Partial<typeof emptySubtitle>, result?: Subtitle) => {
    const picked = result && subtitleMetadata(result)
    uploadVersion.current++
    setChoice(prev => {
      const next = { ...emptySubtitle, ...source }
      const before = effectiveSubtitle(prev)
      const after = effectiveSubtitle(next)
      const same = before?.kind === after?.kind && before?.id === after?.id
      const check = same && prev === choice ? verification.subtitleCheck ?? undefined : undefined
      return { ...next, picked, check, key: prev.key, manual: true, subOffset: same ? prev.subOffset : 0 }
    })
    setAutoFailed(false)
  }

  const remove = (kind: NonNullable<typeof sub>['kind']) => {
    if (!sub || sub.kind === kind) select({})
  }

  const handleCustomSubtitleUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return

    const version = ++uploadVersion.current
    let text: string
    try {
      text = await file.text()
    } catch {
      if (version === uploadVersion.current) notify(t('player.modal.subtitleReadError'), 'error')
      return
    }
    if (version !== uploadVersion.current) return

    const vttContent = file.name.endsWith('.srt')
      ? 'WEBVTT\n\n' + text.replaceAll(/(\d{2}:\d{2}:\d{2}),(\d{3})/g, '$1.$2')
      : text

    const blob = new Blob([vttContent], { type: 'text/vtt' })
    select({ customSubURL: URL.createObjectURL(blob), customSubName: file.name })
    setSearchSource(null)
  }

  useEffect(() => () => {
    if (customSubURL) URL.revokeObjectURL(customSubURL)
  }, [customSubURL])

  // Fetch (with retry) the selected LOCAL embedded subtitle as a VTT blob. Polls
  // while the server reports "extracting"; sets the blob when ready so the track
  // appears without the player hanging. Revokes the previous blob on change.
  // (Placed after mediaToken so its value is available when the effect runs.)
  useEffect(() => {
    setLocalEmbeddedVttURL(prev => {
      if (prev) URL.revokeObjectURL(prev)
      return ''
    })
    if (!info || !isLocalHash(info.infoHash) || embeddedSub === null) return
    let cancelled = false
    localSubtrackBlobURL(info.infoHash, selectedFile, embeddedSub, mediaToken, () => cancelled)
      .then(url => {
        if (cancelled) {
          if (url) URL.revokeObjectURL(url)
          return
        }
        if (url) setLocalEmbeddedVttURL(url)
      })
    return () => { cancelled = true }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [info?.infoHash, selectedFile, embeddedSub, mediaToken])

  const embeddedBlob = useRef('')
  embeddedBlob.current = localEmbeddedVttURL
  useEffect(() => () => {
    if (embeddedBlob.current) URL.revokeObjectURL(embeddedBlob.current)
  }, [])

  // Detect season/episode from title for better subtitle matches
  const parseSeasonEpisode = (title: string): { season?: number; episode?: number; cleanQuery: string } => {
    const match = /[Ss](\d{1,2})[Ee](\d{1,3})/.exec(title)
    if (!match) return { cleanQuery: title }
    return {
      season: Number.parseInt(match[1]),
      episode: Number.parseInt(match[2]),
      cleanQuery: title.slice(0, match.index).trim().replaceAll(/[._]/g, ' '),
    }
  }

  const openSubtitlePanel = async () => {
    setSubOpen(true)
    if (subResults.length > 0 || !result || !info) return
    const version = ++searchVersion.current
    const current = () => version === searchVersion.current
    setSubLoading(true)
    setSubError('')
    try {
      // Prefer hash-based auto search (frame-exact) — single API call, results ranked by relevance.
      // No explicit langs (RF2): the backend default (settings-driven DefaultLanguages) applies,
      // so an admin-configured language list reaches the manual panel too.
      const resp = await subtitlesAuto(info.infoHash, selectedFile)
      if (!current()) return
      setSubResults(resp.results || [])
      setSearchSource(resp.osHash && !resp.hashErr ? 'hash' : 'title')
    } catch {
      if (!current()) return
      // Fall back to plain title search if auto endpoint fails
      try {
        const baseTitle = info.name || result.title
        const { season, episode, cleanQuery } = parseSeasonEpisode(baseTitle)
        // Same RF2 rule as the auto search: omit langs, let the settings-driven backend default apply.
        const data = await subtitlesSearch(cleanQuery || baseTitle, { season, episode })
        if (!current()) return
        setSubResults(data || [])
        setSearchSource('title')
      } catch (error_: any) {
        if (!current()) return
        setSubError(error_?.response?.data?.error || error_.message || t('player.modal.subtitleSearchError'))
      }
    } finally {
      if (current()) setSubLoading(false)
    }
  }

  const changeOffset = (delta?: number) => {
    uploadVersion.current++
    setChoice(prev => ({
      ...prev,
      manual: true,
      check: prev === choice ? verification.subtitleCheck ?? undefined : prev.check,
      subOffset: delta === undefined ? 0 : Math.round((prev.subOffset + delta) * 10) / 10,
    }))
  }

  const trackKey = sub?.kind === 'sidecar' && info ? streamSidecarURL(info.infoHash, sub.id, mediaToken) : ''
  const originals = useSubtitleOffset({ videoRef, mediaToken, trackKey, videoError: opts.videoError, ...choice, fileKey: choice.key, localEmbeddedVttURL })

  const verification = useSubtitleCheck({ choice, setChoice, info, selectedFile, probe: opts.probe, sidecars, originals: originals.current })

  useTrackProbe({
    info, selectedFile, serverReady, setProbe, setSidecars,
    onDiscover: (kind, index) => setChoice(prev => {
      // Check the latest state, including other responses in this React batch.
      if (prev.manual) return prev
      const track = kind === 'embedded' ? { embeddedSub: index } : { sidecarIdx: index }
      if (effectiveSubtitle({ ...prev, ...track })?.kind !== kind) return prev
      return { ...prev, ...emptySubtitle, check: undefined, ...track }
    }),
  })

  useSubtitleAutoFetch({
    info, selectedFile, serverReady,
    isVideoFile: !!info?.files[selectedFile]?.isVideo,
    autoFetchEnabled, manualPicked: choice.manual,
    subActive, embeddedSub, sidecarIdx, customSubURL,
    onReady: (sub) => {
      setChoice(prev => prev.manual || effectiveSubtitle(prev) ? prev : { ...prev, autoSub: sub })
    },
    onFailed: (reason) => {
      const check = rejectionCheck(reason)
      if (check) {
        setChoice(prev => prev.manual || effectiveSubtitle(prev) ? prev : { ...prev, check })
        return
      }
      setAutoFailed(true)
      // Quota is worth a toast (it affects every future fetch today); other
      // failures stay a quiet hint inside the picker.
      if (reason === 'quota') notify(t('player.subtitles.autoQuota'), 'info')
    },
  })

  useEffect(() => {
    if (autoSub) notify(t('player.subtitles.autoApplied'), 'success')
  }, [autoSub, notify, t])

  const resetSubtitlesForFile = (nextFile?: number) => {
    if (nextFile === selectedFile) return
    setProbe(null)
    setChoice({ ...emptySubtitle, key: '', manual: false, subOffset: 0 })
    setSidecars([])
    invalidateRequests()
    clearSearch()
    setAutoFailed(false)
    setSubOpen(false)
  }

  const resetSubtitles = () => {
    resetSubtitlesForFile()
  }

  const subtitleLabel = sub?.kind === 'sidecar' || sub?.kind === 'custom'
    ? t('player.subtitles.labelActive')
    : getSubtitleLabel(embeddedSub, subActive, autoSource, subLoading, autoSub !== null)

  return {
    ...verification,
    subOpen, subResults, subLoading, subError, subActive, subOffset, autoSource,
    embeddedSub, customSubURL, customSubName, localEmbeddedVttURL, sidecars, sidecarIdx,
    autoSub, autoFailed,
    subtitleLabel,
    setSubOpen,
    setSubActive: (id: string | null) => id === null ? remove('external') : select({ subActive: id }, subResults.find(s => s.id === id)),
    setEmbeddedSub: (index: number | null) => index === null ? remove('embedded') : select({ embeddedSub: index }),
    setSidecarIdx: (index: number | null) => index === null ? remove('sidecar') : select({ sidecarIdx: index }),
    handleCustomSubtitleUpload, openSubtitlePanel,
    clearCustomSub: () => remove('custom'),
    pickSubtitle: (s: Subtitle) => select({ subActive: s.id }, s),
    adjustSubOffset: changeOffset,
    resetSubOffset: () => changeOffset(),
    // resets
    resetSubtitles, resetSubtitlesForFile,
  }
}
