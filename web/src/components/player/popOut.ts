import type { SearchResult } from '../../api/client'
import { openInNewTab, playHintOf, playHref } from '../../lib/cardNav'

type PopOutArgs = {
  readonly hash: string
  readonly result: SearchResult
  readonly fileIndex: number
  readonly media: HTMLMediaElement | null
}

// popOutHref is the deep-link that reopens the current playback in another tab:
// same item, same file, at the current position (whole seconds).
export function popOutHref({ hash, result, fileIndex, media }: PopOutArgs): string {
  return playHref(hash, fileIndex >= 0 ? fileIndex : undefined, media?.currentTime, playHintOf(result))
}

// popOutToNewTab pauses the local player (two tabs playing at once is never
// what the user wants) and opens the same playback in a new tab.
export function popOutToNewTab(args: PopOutArgs): void {
  const href = popOutHref(args)
  args.media?.pause()
  openInNewTab(href)
}
