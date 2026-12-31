import { dedupLink, type DedupCheckResult, type DedupMatch } from '../api/client'
import { effectiveMatchesAfterLink, linkableItems, planAfterLink, type DownloadPlan } from '../lib/dedup'
import { interruptionOf, type DownloadSession } from './downloadSession'

export type LinkedPlan = {
  readonly plan: DownloadPlan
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
  readonly formatLinkError: (failed: number, errors: string[]) => string
}

// linkMatchesForPlan links the mount-backed matches and plans the download
// with whatever really linked; a failed link sends those files back to the
// queue instead of hiding them. Returns null when the opening changed.
export async function linkMatchesForPlan(input: LinkPlanInput): Promise<LinkedPlan | null> {
  const initial = planAfterLink(input.hasFileList, [...input.wanted], input.dedup.matches, input.dedup.totalFiles)
  if (initial.kind === 'whole') return { plan: initial, error: '' }
  const items = linkableItems(input.dedup.matches)
  if (items.length === 0) return { plan: initial, error: '' }
  const linked = await dedupLink({
    infoHash: input.infoHash, magnet: input.magnet, name: input.name, items,
  })
  if (interruptionOf(input.session) !== null) return null
  const outcome = effectiveMatchesAfterLink(input.dedup.matches, items, linked)
  const matches: DedupMatch[] = outcome.matches
  const plan = planAfterLink(input.hasFileList, [...input.wanted], matches, input.dedup.totalFiles)
  const error = outcome.failed > 0 ? input.formatLinkError(outcome.failed, outcome.errors) : ''
  return { plan, error }
}
