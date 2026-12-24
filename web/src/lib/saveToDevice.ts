// Saving a finished file to the device in use, from this server's disk or from
// Google Drive, and opening its page in Google Drive.
import type { DownloadEntry } from '../api/downloads'
import { fetchMediaToken, withToken } from '../api/http'
import { downloadLocalFile } from '../api/local-download'
import { publicationGoogleURL, type Publication, type PublicationDestination } from '../api/publication'
import i18n from './i18n'
import { destinationKey } from './publication'

type Owned = Pick<DownloadEntry, 'userId' | 'status' | 'keepSeeding'>

/** The server only hands over the caller's own files, and one kept seeding
 * from Drive is saved through its publication, which checks the Drive access. */
export function ownsFile(d: Owned, userId: number | undefined): boolean {
  return (userId === undefined || d.userId === userId) && d.status !== 'failed' && !d.keepSeeding
}

export const savableDownload = (d: Owned, userId: number | undefined) => d.status === 'completed' && ownsFile(d, userId)

type Tracked = Owned & Pick<DownloadEntry, 'fileIndex'>
const WHOLE = -2

/** The user's download that holds one file of a torrent: its own row, or the
 * one that stands for the whole torrent. */
export function rowOfFile<T extends Tracked>(index: number, shown: T, siblings: readonly T[]): T | undefined {
  const own = [shown, ...siblings].filter(s => s.userId === shown.userId)
  return own.find(s => s.fileIndex === index) ?? own.find(s => s.fileIndex === WHOLE)
}

export const savablePublication = (p: Pick<Publication, 'state'>) => p.state === 'remote_verified'

/** Google can only show a file that was not encrypted before being sent. */
export function opensInGoogle(p: Pick<Publication, 'state' | 'accountId' | 'logicalId'>, destinations: readonly PublicationDestination[]): boolean {
  const target = destinations.find(d => destinationKey(d) === destinationKey(p))
  return savablePublication(p) && !!target && !target.encrypted
}

export const torrentFileURL = (hash: string, index: number) => `/api/stream/${hash}/${index}?download=1`
export const publicationFileURL = (id: string) => `/api/publication/intents/${encodeURIComponent(id)}/file`

export const baseName = (path: string) => path.split('/').pop() || path

/** Old publications have no name, and neither does the server's answer: the
 * asset id at least tells them apart, where a browser would save them all as "file". */
export const publicationFileName = (p: Pick<Publication, 'assetId'>, shown: string) =>
  shown && shown !== p.assetId ? baseName(shown) : p.assetId.replaceAll(/[/:]/g, '_')

const reasons: Record<number, string> = { 403: 'notAllowed', 404: 'notFound', 409: 'notReady', 502: 'unavailable', 503: 'unavailable' }
const failure = (reason = 'generic') => new Error(i18n.t(`saveFile.errors.${reason}`))
const statusOf = (e: unknown) => (e as { response?: { status?: number } })?.response?.status ?? 0

/** Asks for the first byte: a browser download cannot tell why it was refused,
 * it would just save the error or fail in silence. */
async function refusal(url: string): Promise<Error | undefined> {
  const stop = new AbortController()
  try {
    const { ok, status } = await fetch(url, { headers: { Range: 'bytes=0-0' }, signal: stop.signal })
    return ok ? undefined : failure(reasons[status])
  } catch {
    return failure()
  } finally {
    stop.abort()
  }
}

export async function saveToDevice(path: string, name: string): Promise<void> {
  // A download outlives the access token, which must not go in an address.
  const token = await fetchMediaToken().catch(() => { throw failure() })
  const url = withToken(path, token)
  const refused = await refusal(url)
  if (refused) throw refused
  const { error } = await downloadLocalFile(url, name)
  if (error) throw new Error(error)
}

/** The tab opens within the click, or the browser would block it. */
export async function openInGoogle(id: string): Promise<void> {
  const tab = globalThis.open('', '_blank')
  if (!tab) throw failure('popup')
  tab.opener = null
  try {
    tab.location.href = await publicationGoogleURL(id)
  } catch (e) {
    tab.close()
    throw failure(reasons[statusOf(e)])
  }
}
