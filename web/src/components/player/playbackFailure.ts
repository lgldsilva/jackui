import { isLocalHash, type StreamFile, type TorrentInfo } from '../../api/client'
import { formatRate } from '../../lib/format'

// The reasons the server gives when an HLS playlist never became ready
// (waitForMasterPlaylist, internal/handlers/hls.go).
const SERVER_REASONS = ['no_seeds', 'slow_download', 'transcode_failed'] as const
type ServerReason = typeof SERVER_REASONS[number]

export type PlaybackFailure = {
  // timeout: nobody answered in time (also a proxy's 504), so only the torrent
  // itself can explain it. server: it did answer, without a reason we know.
  readonly reason: ServerReason | 'timeout' | 'server' | 'unsupported' | 'playback'
  readonly status?: number
  readonly tokenExpired?: boolean
  readonly preventive?: boolean
  readonly detail?: string
}

export type PlaylistAnswer = { reason?: ServerReason; fileProgress?: number }

// hls.js reports only the status of a failed request; the body is on its XHR.
export function readPlaylistAnswer(networkDetails: unknown): PlaylistAnswer {
  try {
    const body = JSON.parse((networkDetails as XMLHttpRequest).responseText)
    return {
      reason: SERVER_REASONS.find(r => r === body.code),
      fileProgress: typeof body.fileProgress === 'number' ? body.fileProgress : undefined,
    }
  } catch {
    return {}
  }
}

const STARVING_BYTES = 30 * 1024 * 1024

// A file on the server's disk never waits for peers: zero of them is normal.
function isOnDisk(info: TorrentInfo | null, file: StreamFile | undefined): boolean {
  if (info && isLocalHash(info.infoHash)) return true
  return !!file && file.size > 0 && file.downloaded >= file.size
}

function swarmCause(reason: PlaybackFailure['reason'] | undefined, peers: number, downloaded: number) {
  if (reason === 'no_seeds') return 'noSeeds'
  if (reason === 'slow_download') return 'tooSlow'
  if (reason && reason !== 'timeout') return null
  if (peers === 0) return 'noSeeds'
  return reason === 'timeout' || downloaded < STARVING_BYTES ? 'tooSlow' : null
}

const CAUSE_OF = {
  no_seeds: 'conversion', slow_download: 'conversion', transcode_failed: 'conversion',
  timeout: 'noAnswer', server: 'noAnswer', unsupported: 'unsupportedBrowser', playback: 'playback',
} as const

export type FailureCause = 'noSeeds' | 'tooSlow' | 'format' | typeof CAUSE_OF[keyof typeof CAUSE_OF]

// Which explanation the error screen gives (player.failure.<cause>). Without a
// failure the <video> element itself refused the source.
export function explainFailure({ failure, info, selectedFile, isTranscoded }: {
  readonly failure?: PlaybackFailure
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly isTranscoded: boolean
}): { cause: FailureCause; swarm: boolean; values: { rate: string; peers: number } } {
  const file = info?.files?.[selectedFile]
  const peers = info?.peers ?? 0
  const values = { rate: formatRate(info?.downRate ?? 0), peers }
  const swarm = isOnDisk(info, file) ? null : swarmCause(failure?.reason, peers, file?.downloaded ?? 0)
  if (swarm) return { cause: swarm, swarm: true, values }
  if (failure) return { cause: CAUSE_OF[failure.reason], swarm: false, values }
  return { cause: isTranscoded ? 'conversion' : 'format', swarm: false, values }
}
