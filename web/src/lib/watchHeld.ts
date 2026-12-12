import type { WatchHeldItem } from '../api/watch'
import { driveDays } from './driveDirect'

// Pure helpers for the watch folder's held list (WatchHeldSection).

// where is "<alias>/<subdir>" (the folder the file was dropped in).
export function heldWhere(item: Pick<WatchHeldItem, 'alias' | 'subdir'>): string {
  return item.subdir ? `${item.alias}/${item.subdir}` : item.alias
}

// holdKey is the i18n key of why the item waits; a started one says so.
export function holdKey(item: Pick<WatchHeldItem, 'hold' | 'starting'>): string {
  if (item.starting) return 'downloads.watchHeld.starting'
  return item.hold === 'review' ? 'downloads.watchHeld.review' : 'downloads.watchHeld.paused'
}

// uploadDays is the estimated Drive upload time (750 GB/day), 0 when unknown.
export function uploadDays(size: number): number {
  return size > 0 ? driveDays(size) : 0
}

// withoutItem drops id from the list (after start/discard, before the poll).
export function withoutItem(items: readonly WatchHeldItem[], id: number): WatchHeldItem[] {
  return items.filter((i) => i.id !== id)
}

// markStarting flags id as starting (the scanner runs it on its next pass).
export function markStarting(items: readonly WatchHeldItem[], id: number): WatchHeldItem[] {
  return items.map((i) => (i.id === id ? { ...i, starting: true } : i))
}
