import type { SidecarSubtitle } from '../../api/client'

export type SubtitleChoice = {
  /** OpenSubtitles file id. */
  subActive: string | null
  sidecarIdx: number | null
  embeddedSub: number | null
  customSubURL: string | null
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
  if (c.customSubURL) return { body: {}, fate: 'dropped' }
  if (c.sidecarIdx !== null) {
    const format = c.sidecars.find(s => s.index === c.sidecarIdx)?.format
    if (format !== 'srt' && format !== 'vtt') return { body: {}, fate: 'dropped' }
    const ms = offsetMs(c)
    return { body: ms === 0 ? { sidecarIndex: c.sidecarIdx } : { sidecarIndex: c.sidecarIdx, subtitleOffsetMs: ms }, fate: 'sent' }
  }
  if (c.embeddedSub !== null || !c.subActive) return { body: {}, fate: 'none' }
  if (!/^\d{1,20}$/.test(c.subActive)) return { body: {}, fate: 'dropped' }
  const ms = offsetMs(c)
  return { body: ms === 0 ? { subtitleFileId: c.subActive } : { subtitleFileId: c.subActive, subtitleOffsetMs: ms }, fate: 'sent' }
}
