// Why a seed from Drive asked for is not running: the server's fixed reasons
// (internal/publicationseed/path.go) in the user's language.
import type { TFunction } from 'i18next'
import type { Publication, PublicationPack } from '../api/publication'
import { isArchived } from './archive'

/** An empty file: the torrent seeds without it, so it is not a problem. */
export const EMPTY_FILE = 'an empty file has nothing to seed'

const keys: ReadonlyMap<string, string> = new Map(Object.entries({
  'waiting for every file of the pack to be verified before seeding from Drive': 'packIncomplete',
  'drive copy unavailable — mount missing?': 'mountUnavailable',
  'file not found on the Drive mount': 'missing',
  'file on the Drive mount has the wrong size': 'size',
  'torrent metadata not available yet': 'noMetadata',
  'the destination can no longer be seeded from': 'notSeedable',
  'this account may no longer publish to Drive': 'notAllowed',
  'you already have this file downloaded; seed it from Downloads': 'ownDownload',
  [EMPTY_FILE]: 'empty',
  'invalid publication source': 'invalid',
  'unsafe file name or seed path': 'unsafeName',
  'seeding from Drive supports single-file torrents only': 'multiFile',
  'pack files share a path on the Drive mount; seeding from Drive needs distinct file paths': 'duplicateName',
  'a download of this file already exists': 'existing',
  'permission to publish could not be checked': 'permissionUnknown',
  'could not record the seed': 'record',
  "the seed's download was removed": 'removed',
  'the seed was stopped from Downloads': 'stopped',
  'seeding is turned off for this tracker in the settings': 'trackerOff',
  'the torrent is in use; seeding from Drive starts when it is released': 'inUse',
  "this file's seed is archived; unarchive it to seed from Drive": 'archived',
}))

/** The reason in the user's language; one this build does not know as sent. */
export function seedReasonText(t: TFunction, reason: string): string {
  const key = keys.get(reason)
  return key ? t(`publication.seed.reasons.${key}`) : reason
}

type SeedFields = Pick<Publication, 'seedRequested' | 'seedError'> & { readonly archivedAt?: string | null }

/** Why a publication asked to seed does not, '' when it does or is not asked. */
export function pubSeedProblem(p: SeedFields): string {
  if (!p.seedRequested || !p.seedError || p.seedError === EMPTY_FILE || isArchived(p)) return ''
  return p.seedError
}

/** Why a pack asked to seed does not. It seeds whole or not at all, and a failed
 * start is recorded on one file only: one reason stops the pack. Until every
 * file is on Drive the upload is what matters. */
export function packSeedProblem(p: Pick<PublicationPack, 'seedRequested' | 'seedReason' | 'total' | 'archived' | 'running' | 'waiting'>): string {
  if (!p.seedRequested || p.running + p.waiting > 0 || (p.total > 0 && p.archived >= p.total)) return ''
  return p.seedReason ?? ''
}
