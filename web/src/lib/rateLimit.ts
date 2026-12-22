// Bandwidth caps are bytes/sec in the API and KiB/s in every form.
const KIB = 1024
// Mirrors streamer.MaxRateLimit (1 TiB/s).
const MAX_BYTES = 2 ** 40

export type RateDraft = {
  readonly bytes: number // as loaded
  readonly text: string
  readonly edited: boolean
  readonly valid: boolean
}

// n/1024 always has a finite decimal expansion, so no rounding is needed: a
// rounded "0" would read (and be saved back) as unlimited.
const toKiB = (bytes: number): string => (bytes > 0 ? String(bytes / KIB) : '')

export const loadRate = (bytes: number): RateDraft => ({ bytes, text: toKiB(bytes), edited: false, valid: true })

/** valid=false: the browser holds text that is not a number and reports it as ''. */
export const editRate = (d: RateDraft, text: string, valid = true): RateDraft => ({ ...d, text, edited: true, valid })

/** Bytes/sec to save, or null when the text is not an acceptable limit. */
export function rateBytes(d: RateDraft): number | null {
  if (!d.edited) return d.bytes
  if (!d.valid) return null
  const kib = Number(d.text)
  if (d.text.trim() === '' || kib === 0) return 0
  const bytes = Math.round(kib * KIB)
  return bytes >= 1 && bytes <= MAX_BYTES ? bytes : null
}

export function formatKiB(bytes: number, unlimited: string): string {
  return bytes > 0 ? `${Number((bytes / KIB).toFixed(2))} KiB/s` : unlimited
}
