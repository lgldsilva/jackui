import axios from 'axios'
import { api } from './http'
import type { DestinationRef } from '../lib/publication'

// Experimental "Publish to Drive" (backend: JACKUI_PUBLICATION_ENABLED).

export type PublicationDestination = DestinationRef & {
  // True when this node can keep seeding a file published here by reading it
  // back from Drive (the destination has a seed path mounted).
  readonly seedable?: boolean
}

export type Publication = {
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

export const listPublications = async (): Promise<Publication[]> => {
  const { data } = await api.get<Publication[]>('/publication/intents')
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
