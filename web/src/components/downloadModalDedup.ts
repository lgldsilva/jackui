import { dedupLink, type DedupCheckResult } from '../api/client'
import { effectiveMatchesAfterLink, linkableItems, planAfterLink, type DownloadPlan } from '../lib/dedup'
import { interruptionOf, type DownloadSession } from './downloadSession'

export type LinkedPlan = {
  // null: some links failed and there is no file list to pick the rest from.
  readonly plan: DownloadPlan | null
  readonly error: string
}

type LinkPlanInput = {
  readonly dedup: DedupCheckResult
  readonly hasFileList: boolean
  readonly wanted: readonly number[]
  readonly infoHash: string
  readonly magnet: string
  readonly name: string
  readonly session: DownloadSession
  readonly formatLinkError: (failed: number, errors: string[], requeued: boolean) => string
}

// linkMatchesForPlan links the mount-backed matches and plans the download
// of what is still missing, the files whose link failed included. Returns null when the opening changed.
export async function linkMatchesForPlan(input: LinkPlanInput): Promise<LinkedPlan | null> {
  const initial = planAfterLink(input.hasFileList, [...input.wanted], input.dedup.matches, input.dedup.totalFiles)
  if (initial.kind === 'whole') return { plan: initial, error: '' }
  const items = linkableItems(input.dedup.matches)
  if (items.length === 0) return { plan: initial, error: '' }
  const linked = await dedupLink({
    infoHash: input.infoHash, magnet: input.magnet, name: input.name, items,
  })
  if (interruptionOf(input.session) !== null) return null
  const outcome = effectiveMatchesAfterLink(input.dedup.matches, items, linked.linkedFiles)
  if (outcome.failed === 0) return { plan: initial, error: '' }
  const error = input.formatLinkError(outcome.failed, linked.errors, input.hasFileList)
  // Without the list the server would pick a file on its own, maybe a linked one.
  if (!input.hasFileList) return { plan: null, error }
  return { plan: planAfterLink(true, [...input.wanted], outcome.matches, input.dedup.totalFiles), error }
}
