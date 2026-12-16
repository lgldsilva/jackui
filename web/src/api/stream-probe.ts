import { videoCapsParam, refineProbe } from '../lib/videoCaps'
// ffprobe for embedded tracks (audio/subtitle/chapters). Extracted from stream.ts (R3).
import { api } from './http'
import { isLocalHash, localQS, parseLocalHash } from './local-base'
import type { StreamProbe } from './stream-types'

export const streamProbe = async (hash: string, fileIdx: number): Promise<StreamProbe> => {
  if (isLocalHash(hash)) {
    const loc = parseLocalHash(hash)!
    const { data } = await api.get<StreamProbe>(`/local/probe?${localQS(loc.mount, loc.path)}`)
    return refineProbe(data)
  }
  const caps = videoCapsParam()
  const { data } = await api.get<StreamProbe>(`/stream/probe/${hash}/${fileIdx}${caps ? '?caps=' + encodeURIComponent(caps) : ''}`)
  return refineProbe(data)
}
