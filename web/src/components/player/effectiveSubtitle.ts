export type SubtitleSources = {
  customSubURL?: string | null
  sidecarIdx: number | null
  embeddedSub: number | null
  subActive: string | null
  autoSub?: { id: string; language: string; forced?: boolean } | null
}

// Auto and manual OpenSubtitles picks share a file id. Only the virtual
// fallback is eligible for automatic burn-in and excluded from persistence.
export function effectiveSubtitle(s: SubtitleSources) {
  if (s.customSubURL) return { kind: 'custom', id: s.customSubURL } as const
  if (s.sidecarIdx != null) return { kind: 'sidecar', id: s.sidecarIdx } as const
  if (s.embeddedSub != null) return { kind: 'embedded', id: s.embeddedSub } as const
  if (s.subActive) return { kind: 'external', id: s.subActive, auto: false } as const
  if (s.autoSub) return { kind: 'external', id: s.autoSub.id, auto: true } as const
  return null
}
