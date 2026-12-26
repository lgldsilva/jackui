import type { SidecarSubtitle } from '../../api/client'

export type SubtitleChoice = {
  /** OpenSubtitles file id. */
  subActive: string | null
  sidecarIdx: number | null
  embeddedSub: number | null
  customSubURL: string | null
  sidecars: SidecarSubtitle[]
}

export type CastSubtitle = {
  body: { sidecarIndex?: number; subtitleFileId?: string }
  /** 'sent' goes along, 'dropped' cannot, 'none' has nothing to say (no
   *  subtitle, or an embedded one, which the TV reads from the file). */
  fate: 'none' | 'sent' | 'dropped'
}

// castSubtitle says what of the player's subtitle choice a TV can get, in the
// player's own order of precedence (mediaUrls).
export function castSubtitle(c: SubtitleChoice): CastSubtitle {
  if (c.customSubURL) return { body: {}, fate: 'dropped' }
  if (c.sidecarIdx !== null) {
    const format = c.sidecars.find(s => s.index === c.sidecarIdx)?.format
    return format === 'srt' || format === 'vtt'
      ? { body: { sidecarIndex: c.sidecarIdx }, fate: 'sent' }
      : { body: {}, fate: 'dropped' }
  }
  if (c.embeddedSub !== null || !c.subActive) return { body: {}, fate: 'none' }
  return /^\d{1,20}$/.test(c.subActive)
    ? { body: { subtitleFileId: c.subActive }, fate: 'sent' }
    : { body: {}, fate: 'dropped' }
}
