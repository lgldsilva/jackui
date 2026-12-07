import axios from 'axios'
import { api } from './http'
import type { DestinationRef } from '../lib/publication'

// Experimental "Publish to Drive" (backend: JACKUI_PUBLICATION_ENABLED).

export type PublicationDestination = DestinationRef

export type Publication = {
  id: string
  state: string
  accountId: string
  logicalId: string
  assetId: string
  contentSize: number
  failure?: string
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
