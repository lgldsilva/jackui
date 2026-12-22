import { api } from './http'

/** Why files stayed: a stable code, never a path. files 0: not counted. */
export type KeptFiles = { reason: string; files: number }
export type RemovalReport = {
  done: true
  deleted: number
  total: number
  /** Rows still in the list, their files untouched. */
  failed: number[]
  /** Rows that were already gone, or are not the caller's. */
  skipped: number[]
  torrents: { infoHash: string; deletedFiles: number; kept: KeptFiles[] }[]
}
type Answer = RemovalReport | { done: false; removal: string }

/** The removal may have run, but nobody can tell what it deleted. */
export class RemovalUnconfirmed extends Error {}

/** Removes the rows AND their files. All rows of a torrent must go in one call:
 * one left out counts as another download using the files. A long removal goes
 * on without the request, and each question is held by the server until it ends
 * or a few seconds pass. */
export async function downloadRemoveWithFiles(ids: number[]): Promise<RemovalReport> {
  try {
    let { data } = await api.post<Answer>('/downloads/batch/delete', { ids, deleteFiles: true })
    while (data.done === false) data = (await api.get<Answer>(`/downloads/removals/${data.removal}`)).data
    // A server that does not know the flag removes only the rows.
    if (data.done) return data
  } catch (err) {
    const response = (err as { response?: { status: number; data?: { error?: string } } }).response
    if (response?.data?.error && response.status !== 404) throw err
  }
  throw new RemovalUnconfirmed()
}
