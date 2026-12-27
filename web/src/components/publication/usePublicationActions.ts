import { useGoals } from '../../lib/seedGoals'
import { useState } from 'react'
import axios from 'axios'
import { useTranslation } from 'react-i18next'
import {
  archivePublication, cancelPublication, requestPublicationSeed, stopPublicationSeed, unarchivePublication,
} from '../../api/publication'
import { seedErrorMessage } from '../../lib/drivePublications'
import { errMessage } from '../../lib/errMessage'

export type SeedToggle = 'start' | 'stop'

// usePublicationActions wires the card buttons (cancel, seed from Drive, stop
// seeding, archive/unarchive) to the API: one action at a time per card, the error of the last
// failed one, and a reload of the list after every attempt.
export function usePublicationActions(reload: () => unknown) {
  const { t } = useTranslation()
  const goals = useGoals()
  const [busyId, setBusyId] = useState<string | null>(null)
  const [error, setError] = useState('')

  const run = (id: string, call: Promise<unknown>, describe: (e: unknown) => string) => {
    setBusyId(id)
    setError('')
    call
      .catch(e => setError(describe(e)))
      .finally(() => { goals?.invalidate(); setBusyId(null); reload() })
  }

  const cancel = (id: string) =>
    run(id, cancelPublication(id), e => t('publication.cancelFailed', { reason: errMessage(e) }))

  const toggleSeed = (id: string, action: SeedToggle) => {
    const call = action === 'start' ? requestPublicationSeed(id) : stopPublicationSeed(id)
    run(id, call, e => {
      const msg = axios.isAxiosError(e) ? seedErrorMessage(e.response?.status, e.response?.data) : seedErrorMessage(undefined, null)
      return 'text' in msg ? msg.text : t(msg.key)
    })
  }

  // archived=true archives (parks a Drive seed), false unarchives (resumes it).
  const toggleArchive = (id: string, archived: boolean) =>
    run(id, archived ? archivePublication(id) : unarchivePublication(id),
      e => t(archived ? 'archive.publicationArchiveFailed' : 'archive.publicationUnarchiveFailed', { reason: errMessage(e) }))

  return { busyId, error, cancel, toggleSeed, toggleArchive }
}
