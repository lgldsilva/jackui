import { api } from './http'

/** Why files stayed: a stable code, never a path. files 0: not counted. */
export type KeptFiles = { reason: string; files: number }
export type RemovalReport = {
  done: true
  deleted: number
  total: number
  /** Rows that were already gone, or are not the caller's. */
  skipped: number[]
  torrents: { infoHash: string; deletedFiles: number; kept: KeptFiles[] }[]
}
type Answer = RemovalReport | { done: false; removal: string }
type Failure = { response?: { status: number; data?: { done?: boolean; error?: string } } }

/** What the server would remove for some rows: their torrents whole, also what
 * this page has not loaded. selection ties the removal to this answer. archived and
 * archivedLeft: the archived rows that go and that stay (an older server does not say). */
export type RemovalPreview = { rows: number; torrents: number; size: number; selection: string; archived?: number; archivedLeft?: number }

/** Undefined when the server did not say. */
export async function downloadRemovalPreview(ids: number[]): Promise<RemovalPreview | undefined> {
  try {
    const { data } = await api.post<Partial<RemovalPreview>>('/downloads/removals/preview', { ids }, { timeout: 10_000 })
    return data.selection && data.rows ? data as RemovalPreview : undefined
  } catch { return undefined }
}

/** The removal may have run, but nobody can tell what it deleted. */
export class RemovalUnconfirmed extends Error {}

/** Removes the torrents of these rows, whole, AND their files, if they still are
 * what the preview said. A long removal goes on without the request, and each
 * question is held by the server until it ends or a few seconds pass. */
export async function downloadRemoveWithFiles(ids: number[], selection: string): Promise<RemovalReport> {
  let started = false
  try {
    let { data } = await api.post<Answer>('/downloads/batch/delete', { ids, deleteFiles: true, selection })
    while (data.done === false) {
      started = true
      data = (await api.get<Answer>(`/downloads/removals/${data.removal}`)).data
    }
    // A server that does not know the flag removes only the rows.
    if (data.done) return data
  } catch (err) {
    const answer = (err as Failure).response?.data
    // Once it started, only its own end counts: a session that expired or a proxy
    // that failed says nothing about the files.
    if (answer?.error && (answer.done || !started)) throw err
  }
  throw new RemovalUnconfirmed()
}

export const removalChanged = (err: unknown) => (err as Failure).response?.status === 409
