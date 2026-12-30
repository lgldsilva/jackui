import type { SidecarSubtitle } from '../../api/client'
import { effectiveSubtitle, type SubtitleSources } from './effectiveSubtitle'

export type SubtitleChoice = SubtitleSources & {
  sidecars: SidecarSubtitle[]
  /** Player sync offset in seconds (positive delays the subtitle). */
  subOffset?: number
}

export type CastSubtitle = {
  body: { sidecarIndex?: number; subtitleFileId?: string; subtitleOffsetMs?: number }
  /** 'sent' goes along, 'dropped' cannot, 'none' has nothing to say (no
   *  subtitle, or an embedded one, which the TV reads from the file). */
  fate: 'none' | 'sent' | 'dropped'
}

const offsetMs = (c: SubtitleChoice): number => {
  const ms = Math.round((c.subOffset ?? 0) * 1000)
  return Number.isFinite(ms) && ms !== 0 ? ms : 0
}

// castSubtitle says what of the player's subtitle choice a TV can get, in the
// player's own order of precedence (mediaUrls).
export function castSubtitle(c: SubtitleChoice): CastSubtitle {
  const sub = effectiveSubtitle(c)
  if (!sub || sub.kind === 'embedded') return { body: {}, fate: 'none' }
  if (sub.kind === 'custom') return { body: {}, fate: 'dropped' }
  if (sub.kind === 'sidecar') {
    const format = c.sidecars.find(s => s.index === sub.id)?.format
    if (format !== 'srt' && format !== 'vtt') return { body: {}, fate: 'dropped' }
  } else if (!/^\d{1,20}$/.test(sub.id)) return { body: {}, fate: 'dropped' }
  const body: CastSubtitle['body'] = sub.kind === 'sidecar' ? { sidecarIndex: sub.id } : { subtitleFileId: sub.id }
  const ms = offsetMs(c)
  if (ms) body.subtitleOffsetMs = ms
  return { body, fate: 'sent' }
}
