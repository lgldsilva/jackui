import { usePermissions } from '../auth/permissions'

/** Whether this account can use the series page, which searches, reads
 * metadata and queues downloads. */
export function useSeriesAccess(): boolean {
  const { can } = usePermissions()
  return can('downloads') && can('search') && can('stream') && can('play')
}
