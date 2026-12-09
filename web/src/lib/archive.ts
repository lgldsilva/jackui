// Pure helpers for archived items (download rows and Drive publications).
// Archive = the item's download/seed is stopped and it is kept, hidden under
// the "Archived" tab, to be resumed later; unarchive resumes it.

type Archivable = { readonly archivedAt?: string | null }

// isArchived: the server sets archivedAt (an ISO time) while archived.
export function isArchived(x: Archivable): boolean {
  return typeof x.archivedAt === 'string' && x.archivedAt !== ''
}

// splitArchived partitions rows into the live ones (every normal tab) and the
// archived ones (the "Archived" tab only), keeping their order.
export function splitArchived<T extends Archivable>(rows: readonly T[]): { live: T[]; archived: T[] } {
  const live: T[] = []
  const archived: T[] = []
  for (const r of rows) (isArchived(r) ? archived : live).push(r)
  return { live, archived }
}

// archiveTargets picks, from the selected rows, the ones a batch archive
// (archived=true) or unarchive (archived=false) would change.
export function archiveTargets<T extends Archivable & { readonly id: number }>(
  rows: readonly T[], selected: ReadonlySet<number>, archived: boolean,
): T[] {
  return rows.filter(r => selected.has(r.id) && isArchived(r) !== archived)
}
