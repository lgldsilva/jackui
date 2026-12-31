import { canonicalInfoHash } from '../lib/magnet'
import { selectedTotals } from '../lib/driveDirect'
import type { TFn, TorrentItem } from './AddTorrentModal.helpers'

// DrivePlanFailure names the torrent a validation stopped on.
export type DrivePlanFailure = {
  readonly ok: false
  readonly reason: 'noFiles' | 'empty' | 'noSource'
  readonly name?: string
}

// A valid plan counts the files and bytes the request sends (for the
// big-request warning; nothing is capped).
export type DrivePlan = { readonly ok: true; readonly total: number; readonly bytes: number } | DrivePlanFailure

// planDriveItems validates EVERY torrent before the first publication is
// staged, so a bad selection never leaves half the request published.
export function planDriveItems(items: readonly TorrentItem[]): DrivePlan {
  let total = 0
  let bytes = 0
  for (const item of items) {
    // A source the submit cannot resolve would throw mid-batch, after earlier
    // torrents were already published. Canonicalize it here (a base32 or
    // local pseudo-hash is not publishable).
    if (!canonicalInfoHash(item.infoHash, item.magnet)) return { ok: false, reason: 'noSource', name: item.name }
    const files = item.files ?? []
    if (files.length === 0) return { ok: false, reason: 'noFiles', name: item.name }
    const picked = selectedTotals(files, item.selectedFiles)
    if (picked.count === 0) return { ok: false, reason: 'empty', name: item.name }
    total += picked.count
    bytes += picked.bytes
  }
  return { ok: true, total, bytes }
}

// driveItemTotals is what a valid Drive request of `items` sends (files and
// bytes), or null when it would be refused anyway (the submit says why).
export function driveItemTotals(items: readonly TorrentItem[]): { readonly count: number; readonly bytes: number } | null {
  const plan = planDriveItems(items.filter(item => !item.loading && !item.error))
  return plan.ok ? { count: plan.total, bytes: plan.bytes } : null
}

// drivePlanMessage formats a planned failure with the shared publication
// reasons, naming the torrent the failure is about.
export function drivePlanMessage(t: TFn, plan: DrivePlanFailure): string {
  const reason = plan.reason === 'noSource'
    ? t('downloads.addTorrent.driveNoSource')
    : t(`publication.direct.validation.${plan.reason}`)
  return plan.name ? t('downloads.addTorrent.driveItemInvalid', { name: plan.name, reason }) : reason
}

