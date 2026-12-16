import type { StreamProbe } from '../api/stream-types'

// Conservative hints. An unknown capability only leaves the server's
// default policy in place. Never infer container support from a codec alone.
const types: Record<string, string> = {
  hevc: 'video/mp4; codecs="hvc1.1.6.L93.B0"',
  av1: 'video/mp4; codecs="av01.0.08M.08"',
  mkv: 'video/x-matroska; codecs="avc1.42E01E,mp4a.40.2"',
  ac3: 'audio/mp4; codecs="ac-3"',
  eac3: 'audio/mp4; codecs="ec-3"',
}

export function videoCapsParam(): string {
  if (typeof document === 'undefined') return ''
  const video = document.createElement('video')
  return Object.keys(types).filter(key => video.canPlayType(types[key]) === 'probably').join(',')
}

function codecString(p: StreamProbe) {
  const level = p.videoLevel
  if (level == null || level < 0) return
  if (p.videoCodec === 'hevc' && (p.videoProfile === 'Main' || p.videoProfile === 'Main 10')) {
    const profile = p.videoProfile === 'Main' ? '1.6' : '2.4'
    return `hvc1.${profile}.L${level}.B0`
  }
  if (p.videoCodec === 'av1' && p.videoProfile === 'Main' && p.videoPixelFormat) {
    const depth = p.videoPixelFormat.includes('10') ? '10' : '08'
    return `av01.0.${String(level).padStart(2, '0')}M.${depth}`
  }
}

// Refine the coarse clientcaps decision when the probe reports enough facts.
// A missing field or unsupported API is not evidence of a decoding failure.
export async function refineProbe(p: StreamProbe): Promise<StreamProbe> {
  const { videoWidth: width, videoHeight: height, videoBitrate: bitrate, videoFrameRate: framerate } = p
  const codec = codecString(p)
  if (!width || !height || !bitrate || !framerate || !codec || !navigator.mediaCapabilities?.decodingInfo) return p
  if (!['mp4', 'mov', 'webm', 'm4v', 'isom', 'mp42'].includes(p.container ?? '')) return p
  const mime = p.container === 'webm' ? 'video/webm' : 'video/mp4'
  try {
    const { supported } = await navigator.mediaCapabilities.decodingInfo({
      type: 'file', video: { contentType: `${mime}; codecs="${codec}"`, width, height, bitrate, framerate },
    })
    if (!supported) return { ...p, playMethod: 'transcode', needsTranscode: true, reason: 'decoder' }
  } catch { /* unsupported configuration, keep the server decision */ }
  return p
}
