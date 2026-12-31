// Subtitles: OpenSubtitles search (/api/subtitles/*), OS-hash auto-search and
// the .srt/.vtt sidecars that live INSIDE the torrent (or next to the local file).
// Detects the local pseudo info-hash and routes to /api/local/*. Extracted from
// client.ts (god-file, #417).
import { api, privately, withToken } from './http'
import { isLocalHash, parseLocalHash, localQS, withViewAs } from './local'

// ─── Sidecar subtitles inside torrent ──────────────────────────────────────

export type SidecarSubtitle = {
  index: number
  path: string
  size: number
  language: string
  format: 'srt' | 'vtt' | 'ass' | 'ssa' | 'sub'
}

// In-memory cache popularized by streamSidecars(local) — maps
// `${hash}:${index}` → filename, read by streamSidecarURL to build the
// `?name=`. Without it the backend would have to re-list the dir on every call.
const localSidecarNameCache = new Map<string, string>()

export const streamSidecars = async (hash: string, fileIdx: number): Promise<SidecarSubtitle[]> => {
  if (isLocalHash(hash)) {
    const loc = parseLocalHash(hash)!
    type LocalSub = { name: string; size: number; language: string; format: SidecarSubtitle['format']; match: number }
    const { data } = await api.get<LocalSub[]>(`/local/sidecars?${localQS(loc.mount, loc.path)}`)
    return data.map((s: LocalSub, i: number) => {
      localSidecarNameCache.set(`${hash}:${i}`, s.name)
      return {
        index: i,
        path: s.name,
        size: s.size,
        language: s.language,
        format: s.format,
      }
    })
  }
  const { data } = await api.get<SidecarSubtitle[]>(`/stream/sidecars/${hash}/${fileIdx}`)
  return data
}
export const streamSidecarURL = (hash: string, fileIdx: number, tokenOverride?: string): string => {
  if (isLocalHash(hash)) {
    const loc = parseLocalHash(hash)!
    const name = localSidecarNameCache.get(`${hash}:${fileIdx}`) ?? ''
    if (name) {
      return withToken(`/api/local/sidecar?${localQS(loc.mount, loc.path)}&name=${encodeURIComponent(name)}`, tokenOverride)
    }
    return withToken(`/api/local/sidecar?${localQS(loc.mount, loc.path)}&index=${fileIdx}`, tokenOverride)
  }
  return withToken(`/api/stream/sidecar/${hash}/${fileIdx}`, tokenOverride)
}

// ─── Subtitles ──────────────────────────────────────────────────────────────

export type Subtitle = {
  id: string
  language: string
  release: string
  fileName?: string
  season?: number
  episode?: number
  url: string
  uploaderName: string
  downloads: number
  hearingImpaired: boolean
  forced?: boolean
  trusted: boolean
}

export const subtitlesEnabled = async (): Promise<boolean> => {
  const { data } = await api.get<{ enabled: boolean }>('/subtitles/enabled')
  return data.enabled
}

export const subtitlesSearch = async (
  q: string,
  opts: { season?: number; episode?: number; langs?: string } = {},
): Promise<Subtitle[]> => {
  const params = new URLSearchParams({ q })
  if (opts.langs) params.set('langs', opts.langs)
  if (opts.season) params.set('season', String(opts.season))
  if (opts.episode) params.set('episode', String(opts.episode))
  const { data } = await api.get<Subtitle[]>(`/subtitles/search?${params}`)
  return data
}

export const subtitleDownloadURL = (fileId: string, tokenOverride?: string): string =>
  withToken(`/api/subtitles/download/${fileId}`, tokenOverride)

export type AutoSubtitlesResponse = {
  osHash: string
  osSize: number
  hashErr?: string
  file: string
  results: Subtitle[]
}

// Stremio-style auto subtitle search: uses OS file hash from the active stream
export const subtitlesAuto = async (
  hash: string,
  fileIdx: number,
  langs = 'pt-BR,pt',
): Promise<AutoSubtitlesResponse> => {
  if (isLocalHash(hash)) {
    const loc = parseLocalHash(hash)!
    const { data } = await api.get<AutoSubtitlesResponse>(
      `/local/subtitles/auto?${localQS(loc.mount, loc.path)}&langs=${encodeURIComponent(langs)}`,
    )
    return data
  }
  const { data } = await api.get<AutoSubtitlesResponse>(
    `/subtitles/auto/${hash}/${fileIdx}?langs=${encodeURIComponent(langs)}`,
  )
  return data
}

// ─── Subtitle defaults settings (settings page; W2) ────────────────────────

// Wire shape of GET/POST /api/settings/subtitles (see internal/handlers/
// settings_subtitles.go). Deliberately mirrors the backend body exactly: the
// config's OpenSubtitles credentials are never exposed to the web.
export type SubtitleSettings = {
  default_languages: string // comma-separated, order = preference ("pt-BR,pt")
  auto_fetch: boolean
  burn_default: boolean
}

export const getSubtitleSettings = async (): Promise<SubtitleSettings> => {
  const { data } = await api.get<SubtitleSettings>('/settings/subtitles')
  return data
}

// saveSubtitleSettings POSTs the form values; the backend echoes the NORMALIZED
// saved values (default_languages trimmed/validated) — the caller adopts them so
// the UI shows exactly what stuck.
export const saveSubtitleSettings = async (s: SubtitleSettings): Promise<SubtitleSettings> => {
  const { data } = await api.post<SubtitleSettings>('/settings/subtitles', s)
  return {
    default_languages: data.default_languages,
    auto_fetch: data.auto_fetch,
    burn_default: data.burn_default,
  }
}

// ─── Auto-fetch status (auto pipeline; W2 polls it) ────────────────────────

export type SubtitleAutoStatus = {
  status: 'none' | 'pending' | 'ready' | 'failed'
  reason?: string // 'no_results' | 'quota' | 'no_api_key' | 'error' | undefined
  subtitle?: {
    id: string // OpenSubtitles file id
    language: string // e.g. 'pt-BR'
    vttUrl: string // ready-to-use <track src> (points at /api/subtitles/download/:id)
    hearingImpaired?: boolean
    forced?: boolean
  }
}

// subtitleAutoStatus reads the auto-fetch pipeline state for a stream file.
// Resolves 200 with a status field (pending/ready/failed are PIPELINE states,
// not HTTP errors); HTTP errors (404 inactive torrent, 400 bad params, network)
// propagate to the caller — the poller decides how to react. Local files keep
// the pseudo-hash routing (backend resolves mount/path from the hash itself)
// and carry the admin view-as ?user= override like every other local call
// (withViewAs — local-base.ts — no-ops when no user is selected).
export const subtitleAutoStatus = async (
  hash: string,
  fileIdx: number,
  signal?: AbortSignal,
  privatePlayback = false,
): Promise<SubtitleAutoStatus> => {
  const url = isLocalHash(hash)
    ? withViewAs(`/local/subtitles/auto/${hash}/${fileIdx}`)
    : `/stream/${hash}/${fileIdx}/subtitles/auto`
  const { data } = await api.get<SubtitleAutoStatus>(url, { signal, ...privately(privatePlayback) })
  return {
    ...data,
    // Backend sends reason: "" when there is nothing to report; the frozen
    // client shape uses undefined for that case.
    reason: data.reason || undefined,
    // vttUrl feeds a <track src>, which cannot carry Authorization headers —
    // append the token the same way subtitleDownloadURL does.
    subtitle: data.subtitle
      ? { ...data.subtitle, vttUrl: withToken(data.subtitle.vttUrl) }
      : undefined,
  }
}

export type SubtitleCheck = {
  language: 'yes' | 'no' | 'unknown'
  video: 'other' | 'suspect' | 'unknown'
}

export type CheckRequest = {
  video: string
  duration?: number
  language?: string
  fileName?: string
  release?: string
  season?: number
  episode?: number
  forced?: boolean
} & ({ id: string } | { text: string })

export async function checkSubtitle(request: CheckRequest, signal: AbortSignal) {
  const { data } = await api.post<SubtitleCheck>('/subtitles/check', request, { signal })
  return data
}
