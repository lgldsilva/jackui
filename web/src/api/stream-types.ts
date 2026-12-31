// Shared types for the /api/stream* modules. Isolated here so
// stream.ts, local.ts and the sibling modules import without cycles (R3 follow-up).

export type StreamFile = {
  index: number
  path: string
  size: number
  isVideo: boolean
  downloaded: number
  progress: number
  priority: 'none' | 'low' | 'normal' | 'high'
}

export type TorrentInfo = {
  infoHash: string
  name: string
  totalSize: number
  files: StreamFile[]
  activePeers?: number
  peers: number
  seeders: number
  downRate: number
  upRate: number
  bytesDownloaded?: number
  bytesUploaded?: number
  progress: number
  primaryFile: number
  status?: 'downloading' | 'paused' | 'seeding' | 'complete'
  priority?: 'low' | 'normal' | 'high' | ''
  trackers?: string[]
  stalled?: boolean
  // Authoritative decision returned by /api/local/play for pseudo-hashes.
  localPlaybackKind?: 'direct' | 'hls'
}

export type StreamHealth = {
  known: boolean
  active: boolean
  refreshing: boolean
  seeders?: number
  peers?: number
  available?: boolean
  checkedAt?: string
}

export type TrackerScrape = {
  tracker: string
  seeders: number
  leechers: number
  ok: boolean
}

export type CacheEntry = {
  path: string
  size: number
  modTime: string
  isActive: boolean
  isFavorite: boolean
  infoHash?: string
}

export type StreamCacheStats = {
  dataDir: string
  totalSize: number
  maxSize: number
  numActive: number
  entries: CacheEntry[]
  diskFree: number
  diskTotal: number
  evictedCount: number
  evictedBytes: number
  lastEvictionAt?: string
  /** Why the expiry by days removes nothing right now. */
  expiryBlocked?: 'downloads_in_cache' | 'favorites'
  expiryBlockedBy?: number
}

export type StorageBackend = 'file' | 'mmap'

export type StreamSettings = {
  maxDownloadRate: number
  maxUploadRate: number
  readaheadMB: number
  storageBackend: StorageBackend
  maxConnsPerTorrent: number
  halfOpenConns: number
  peersHighWater: number
  pieceHashers: number
  maxCacheGB: number
  cacheTTLDays: number
  cacheTTLFavorites: boolean
  seedTrackers: string[]
  hlsMediaRenditions: boolean
}

export type StreamSettingsDefaults = {
  readaheadMB: number
  maxConnsPerTorrent: number
  halfOpenConns: number
  peersHighWater: number
  pieceHashers: number
}

export type StreamSettingsResponse = StreamSettings & { defaults: StreamSettingsDefaults; rateLimits: StreamLimits }

export type StreamRate = {
  downRate: number
  upRate: number
  activeTorrents: number
}

export type StreamFavorite = {
  name: string
  infoHash: string
  magnet: string
  userId: number
  favoritedAt: string
  reason: 'manual' | 'auto-5min'
  folderId: number | null
  totalSize?: number
  seeders?: number
}

export type FavoriteFolder = {
  id: number
  userId: number
  name: string
  parentId: number | null
  position: number
  hidden?: boolean
  createdAt: string
}

export type ImportResult = { infoHash: string; name: string; magnet: string }

export type MediaTrack = {
  index: number
  type: 'audio' | 'subtitle'
  codec: string
  language?: string
  title?: string
  default: boolean
  forced?: boolean
  channels?: number
  image?: boolean
}

export type MediaChapter = {
  index: number
  startSec: number
  endSec?: number
  title?: string
}

export type StreamProbe = {
  durationSec?: number
  playMethod?: 'direct' | 'transcode'
  reason?: string
  videoWidth?: number
  videoHeight?: number
  videoBitrate?: number
  videoFrameRate?: number
  videoProfile?: string
  videoLevel?: number
  videoPixelFormat?: string
  audio: MediaTrack[]
  subtitles: MediaTrack[]
  chapters?: MediaChapter[]
  videoCodec?: string
  container?: string
  audioCodec?: string
  needsTranscode?: boolean
  transcodeReason?: string
}

export type StreamPriority = 'low' | 'normal' | 'high'

// Global caps in bytes/sec, 0 = unlimited. down/up are the saved base;
// effective* are in force now (they differ while a scheduled window is active).
export type StreamLimits = {
  down: number
  up: number
  effectiveDown: number
  effectiveUp: number
  window?: string
  envManaged?: ('down' | 'up')[]
}
