import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ShieldCheck } from 'lucide-react'
import {
  getMigration, listMigrations, pauseMigration, startMigration, type MigrationStatus,
} from '../../api/encMigration'
import { anyRunning, type MigrationAction } from '../../lib/migrationView'
import { errMessage } from '../../lib/errMessage'
import MigrationRow, { type LegacyCount } from './MigrationRow'

export const MIGRATION_POLL_MS = 2000

function replaceStatus(list: MigrationStatus[], next: MigrationStatus): MigrationStatus[] {
  return list.map((s) => (s.mount === next.mount ? { ...s, ...next } : s))
}

// EncryptionMigrationCard is the admin view of the per-mount migration of a
// pre-existing plaintext library: start, pause, resume, live progress and the
// plaintext files left. Hidden when no mount is encrypted.
export default function EncryptionMigrationCard() {
  const { t } = useTranslation()
  const [list, setList] = useState<MigrationStatus[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [legacy, setLegacy] = useState<Record<string, LegacyCount>>({})

  const load = useCallback(async () => {
    try {
      setList(await listMigrations())
    } catch (e: unknown) {
      setError(errMessage(e))
    }
  }, [])

  useEffect(() => { void load() }, [load])

  const polling = list !== null && anyRunning(list)
  useEffect(() => {
    if (!polling) return undefined
    const id = setInterval(() => { void load() }, MIGRATION_POLL_MS)
    return () => clearInterval(id)
  }, [polling, load])

  const act = async (mount: string, action: Exclude<MigrationAction, null>) => {
    setBusy(mount)
    setError('')
    try {
      const next = action === 'pause' ? await pauseMigration(mount) : await startMigration(mount)
      setList((l) => (l ? replaceStatus(l, next) : l))
      setLegacy((m) => ({ ...m, [mount]: undefined }))
    } catch (e: unknown) {
      setError(errMessage(e))
    } finally {
      setBusy('')
    }
  }

  const count = async (mount: string) => {
    setLegacy((m) => ({ ...m, [mount]: 'loading' }))
    try {
      const s = await getMigration(mount, true)
      setLegacy((m) => ({ ...m, [mount]: { files: s.legacyFiles ?? 0, bytes: s.legacyBytes ?? 0 } }))
    } catch (e: unknown) {
      setLegacy((m) => ({ ...m, [mount]: undefined }))
      setError(errMessage(e))
    }
  }

  if (!list?.length && !error) return null
  return (
    <section className="card flex flex-col gap-3" aria-labelledby="enc-migration-title">
      <h2 id="enc-migration-title" className="text-lg font-semibold text-text-primary flex items-center gap-2">
        <ShieldCheck className="w-5 h-5 text-blue-400" aria-hidden="true" />
        {t('encMigration.title')}
      </h2>
      <p className="text-sm text-text-secondary">{t('encMigration.description')}</p>
      {error && <p role="alert" className="text-sm text-red-400">{error}</p>}
      <ul className="flex flex-col gap-2">
        {(list ?? []).map((s) => (
          <MigrationRow key={s.mount} status={s} busy={busy === s.mount} legacy={legacy[s.mount]}
            onAction={(a) => { void act(s.mount, a) }} onCount={() => { void count(s.mount) }} />
        ))}
      </ul>
    </section>
  )
}
