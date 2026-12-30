import axios from 'axios'
import { api } from './http'
import type { DestinationRef } from '../lib/publication'

// Experimental "Publish to Drive" (backend: JACKUI_PUBLICATION_ENABLED).

export type PublicationDestination = DestinationRef & {
  // True when this node can keep seeding a file published here by reading it
  // back from Drive (the destination has a seed path mounted).
  readonly seedable?: boolean
  readonly seedNode?: string
  // Files are encrypted before being sent: Google cannot show them.
  readonly encrypted?: boolean
}

export type Publication = {
  trackerDomains?: string[]
  id: string
  state: string
  accountId: string
  logicalId: string
  assetId: string
  contentSize: number
  // Original file name inside the torrent; may be ''.
  name: string
  // local_seed = published from a completed download; swarm = streamed
  // straight from the swarm to Drive (POST /publication/direct).
  sourceMode: 'local_seed' | 'swarm'
  // Bytes uploaded so far; present only when the node serving the request runs it.
  progressBytes?: number
  // Upload speed (bytes/s) while it runs, whichever node runs it.
  rateBps?: number
  failure?: string
  // Seeding from Drive (swarm publications only): requested by the owner,
  // actually seeding now, and the last reason it could not start.
  seedRequested?: boolean
  seeding?: boolean
  seedError?: string
  // Set while archived: listed only under the "Archived" tab, and its Drive
  // seed (if any) is parked until unarchived (seedRequested is kept).
  archivedAt?: string | null
  // Node running the publication, and the node the owner picked for it
  // (absent = automatic: the node that received the request).
  nodeId?: string
  targetNodeId?: string
  createdAt: string
  updatedAt: string
}

// null when the feature is off on this server (the routes are not mounted).
export const listPublicationDestinations = async (): Promise<PublicationDestination[] | null> => {
  try {
    const { data } = await api.get<PublicationDestination[]>('/publication/destinations')
    return data || []
  } catch (e) {
    if (axios.isAxiosError(e) && e.response?.status === 404) return null
    throw e
  }
}

// standalone leaves out the files of packs (listed by listPublicationPacks).
export const listPublications = async (standalone = false): Promise<Publication[]> => {
  const { data } = await api.get<Publication[]>('/publication/intents', standalone ? { params: { standalone: 1 } } : undefined)
  return data || []
}

export type PublishedFile = Pick<Publication, 'assetId' | 'state'> & DestinationRef

// Every file the user publishes of these torrents (up to 1000), archived and
// cancelled ones included: unlike the lists, it leaves nothing out.
export const lookupPublishedFiles = async (infoHashes: readonly string[]): Promise<PublishedFile[]> => {
  const { data } = await api.post<PublishedFile[]>('/publication/files/lookup', { infoHashes })
  return data || []
}

export const publishDownload = async (downloadId: number, dest: DestinationRef): Promise<Publication> => {
  const { data } = await api.post<Publication>('/publication/intents', { downloadId, accountId: dest.accountId, logicalId: dest.logicalId })
  return data
}

export type DirectPublishInput = {
  magnet: string
  infoHash: string
  fileIndex: number
  accountId: string
  logicalId: string
  // Keep seeding the file from Drive once it is published.
  seed?: boolean
  // Node that runs the upload; omitted = automatic.
  targetNodeId?: string
}

// A node a direct publication may run on. self = the node serving this
// request (where "automatic" runs).
export type PublicationNode = {
  id: string
  online: boolean
  lastSeen: string
  self: boolean
}

// null when the server offers no node choice (route not mounted).
export const listPublicationNodes = async (): Promise<PublicationNode[] | null> => {
  try {
    const { data } = await api.get<PublicationNode[]>('/publication/nodes')
    return data || []
  } catch (e) {
    if (axios.isAxiosError(e) && e.response?.status === 404) return null
    throw e
  }
}

// publishDirect asks the node to download one file from the swarm and upload
// it straight to Drive, without keeping a local copy.
export const publishDirect = async (input: DirectPublishInput): Promise<Publication> => {
  const { data } = await api.post<Publication>('/publication/direct', input)
  return data
}

// cancelPublication stops a staged or running publication (409 when too late).
export const cancelPublication = async (id: string): Promise<Publication> => {
  const { data } = await api.delete<Publication>(`/publication/intents/${encodeURIComponent(id)}`)
  return data
}

// requestPublicationSeed asks the node to seed a published swarm file by
// reading it back from Drive (404 unknown, 409 not direct, 422 not seedable).
export const requestPublicationSeed = async (id: string): Promise<Publication> => {
  const { data } = await api.post<Publication>(`/publication/intents/${encodeURIComponent(id)}/seed`)
  return data
}

// stopPublicationSeed stops seeding a publication from Drive.
export const stopPublicationSeed = async (id: string): Promise<Publication> => {
  const { data } = await api.delete<Publication>(`/publication/intents/${encodeURIComponent(id)}/seed`)
  return data
}

// archivePublication hides a publication under the "Archived" tab and parks
// its Drive seed; unarchivePublication brings it back (404 when unknown).
export const archivePublication = async (id: string): Promise<Publication> => {
  const { data } = await api.put<Publication>(`/publication/intents/${encodeURIComponent(id)}/archive`)
  return data
}

export const unarchivePublication = async (id: string): Promise<Publication> => {
  const { data } = await api.delete<Publication>(`/publication/intents/${encodeURIComponent(id)}/archive`)
  return data
}

// ─── Batches and packs ─────────────────────────────────────────────────────

export type DirectBatchInput = {
  magnet: string
  infoHash: string
  // The files to send; omitted with all=true (every file of the torrent).
  fileIndices?: number[]
  all?: boolean
  accountId: string
  logicalId: string
  seed?: boolean
  targetNodeId?: string
  // Folder under the destination; a file already published keeps its own.
  subdir?: string
  // The only files to send again if their upload was cancelled; the others
  // stay cancelled and come back as skipped. Absent: every one is sent again.
  restage?: number[]
}

// A file a batch did not create: refused, or published before (in folder).
export type BatchFileResult = { index: number; status: 'failed' | 'existing' | 'skipped'; error?: string; folder?: string }

// A batch job: the server creates one publication per file, on its own (the
// tab may close). total is 0 until the torrent's metadata is known.
export type BatchJob = {
  id: string
  status: 'running' | 'finished' | 'aborted'
  total: number
  done: number
  created: number
  existing: number
  skipped: number
  failed: number
  firstError?: string
  // Absent for a batch too big to list, or an older server.
  files?: BatchFileResult[]
  error?: string
  startedAt: string
  finishedAt?: string
}

// publishDirectBatch asks the server to send many files of one torrent to
// Drive (202 with the job; the same request again returns the same job).
export const publishDirectBatch = async (input: DirectBatchInput): Promise<BatchJob> => {
  const { data } = await api.post<BatchJob>('/publication/direct/batch', input)
  return data
}

export const getBatchJob = async (id: string): Promise<BatchJob> => {
  const { data } = await api.get<BatchJob>(`/publication/direct/batch/${encodeURIComponent(id)}`)
  return data
}

// A pack: every file of one multi-file torrent sent to one Drive destination.
export type PublicationPack = {
  replacementStatus?: 'saved' | 'waiting' | 'paused' | 'seeding' | 'incomplete' | 'unavailable' | 'busy' | 'invalid' | 'refused'
  trackerDomains?: string[]
  infoHash: string
  accountId: string
  logicalId: string
  folder: string
  total: number
  running: number
  waiting: number
  verified: number
  cancelled: number
  failed: number
  archived: number
  totalBytes: number
  verifiedBytes: number
  // Bytes read so far of the files running on the node serving the page.
  progressBytes?: number
  // Summed upload speed (bytes/s) of the files uploading now, on any node.
  rateBps?: number
  seedRequested: number
  seedErrors?: number
  // The most common reason among seedErrors.
  seedReason?: string
  seedPending?: number
  seeding: number
  nodes: string[]
  createdAt: string
  updatedAt: string
  // Set while Drive throttles the pack's account on one of its nodes (a
  // rate limit or the daily upload quota): that node's uploads wait until
  // then, nothing fails.
  throttledUntil?: string
  throttleReason?: string
  throttledNode?: string
}

export type PackFilter = 'all' | 'active' | 'failed' | 'done'

export type PackRef = Pick<PublicationPack, 'infoHash' | 'accountId' | 'logicalId'>

// null when the server has no pack routes (older server).
export const listPublicationPacks = async (): Promise<PublicationPack[] | null> => {
  try {
    const { data } = await api.get<PublicationPack[]>('/publication/packs')
    return data || []
  } catch (e) {
    if (axios.isAxiosError(e) && e.response?.status === 404) return null
    throw e
  }
}

export const listPackPublications = async (
  pack: PackRef, filter: PackFilter, offset: number, limit: number,
): Promise<Publication[]> => {
  const { data } = await api.get<Publication[]>(`/publication/packs/${encodeURIComponent(pack.infoHash)}/intents`, {
    params: { accountId: pack.accountId, logicalId: pack.logicalId, filter, offset, limit },
  })
  return data || []
}

// cancelPack cancels every file of the pack still waiting or uploading.
export const cancelPack = async (pack: PackRef): Promise<number> => {
  const { data } = await api.post<{ cancelled: number }>(`/publication/packs/${encodeURIComponent(pack.infoHash)}/cancel`,
    { accountId: pack.accountId, logicalId: pack.logicalId })
  return data.cancelled
}

// resumePack queues every cancelled file of the pack again.
export const resumePack = async (pack: PackRef): Promise<number> => {
  const { data } = await api.post<{ resumed: number }>(`/publication/packs/${encodeURIComponent(pack.infoHash)}/resume`,
    { accountId: pack.accountId, logicalId: pack.logicalId })
  return data.resumed
}

export async function setPackSeed(pack: PackRef, start: boolean): Promise<number> {
  const url = `/publication/packs/${encodeURIComponent(pack.infoHash)}/seed`
  const data = { accountId: pack.accountId, logicalId: pack.logicalId }
  const response = await api.request<{ changed: number }>({ method: start ? 'POST' : 'DELETE', url, data })
  return response.data.changed
}

// replacePackTorrent gives a pack seeding from Drive the .torrent its tracker
// issued again; the original one undoes it.
export async function replacePackTorrent(pack: PackRef, file: File): Promise<{ undone: boolean }> {
  const form = new FormData()
  form.append('accountId', pack.accountId)
  form.append('logicalId', pack.logicalId)
  form.append('file', file)
  const url = `/publication/packs/${encodeURIComponent(pack.infoHash)}/torrent`
  return (await api.post<{ undone: boolean }>(url, form, { headers: { 'Content-Type': 'multipart/form-data' } })).data
}

/** Address of a published file's page in Google Drive. */
export const publicationGoogleURL = async (id: string): Promise<string> =>
  (await api.get<{ url: string }>(`/publication/intents/${encodeURIComponent(id)}/google`)).data.url
