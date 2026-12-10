import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Share2, Trash2, UserPlus } from 'lucide-react'
import { Sheet } from '../Sheet'
import type { LocalEntry } from '../../api/client'
import {
  createShare,
  listItemShares,
  listShareRecipients,
  revokeShare,
  shareErrorKey,
  type LocalShare,
  type ShareRecipient,
} from '../../api/shares'
import { errMessage } from '../../lib/errMessage'

type Props = {
  readonly mount: string
  /** The item to share; null keeps the dialog closed. */
  readonly entry: LocalEntry | null
  readonly onClose: () => void
}

function useShareErrorText() {
  const { t } = useTranslation()
  return (e: unknown) => {
    const key = shareErrorKey(e)
    return key ? t(key) : errMessage(e)
  }
}

function GrantList({ grants, onRevoke, busyId }: {
  readonly grants: LocalShare[]
  readonly onRevoke: (g: LocalShare) => void
  readonly busyId: string
}) {
  const { t } = useTranslation()
  if (grants.length === 0) {
    return <p className="text-xs text-text-muted">{t('local.share.noGrants')}</p>
  }
  return (
    <ul className="space-y-1.5">
      {grants.map((g) => (
        <li key={g.id} className="flex items-center gap-2 px-3 py-2 rounded-lg bg-surface-secondary border border-default text-sm">
          <span className="flex-1 min-w-0 truncate text-text-primary">{g.recipientUsername}</span>
          <span className="text-[11px] text-text-muted">
            {g.canWrite ? t('local.share.canEdit') : t('local.share.readOnly')}
          </span>
          <button
            type="button"
            onClick={() => onRevoke(g)}
            disabled={busyId === g.id}
            aria-label={t('local.share.revokeFor', { user: g.recipientUsername })}
            title={t('local.share.revoke')}
            className="p-1 rounded text-red-400 hover:bg-red-500/10 disabled:opacity-50"
          >
            <Trash2 className="w-4 h-4" />
          </button>
        </li>
      ))}
    </ul>
  )
}

function AddShareForm({ recipients, busy, onAdd }: {
  readonly recipients: ShareRecipient[]
  readonly busy: boolean
  readonly onAdd: (recipientUserId: number, canWrite: boolean) => void
}) {
  const { t } = useTranslation()
  const [recipient, setRecipient] = useState('')
  const [canWrite, setCanWrite] = useState(false)

  const submit = (ev: React.FormEvent) => {
    ev.preventDefault()
    if (!recipient) return
    onAdd(Number(recipient), canWrite)
    setRecipient('')
    setCanWrite(false)
  }

  if (recipients.length === 0) {
    return <p className="text-xs text-text-muted">{t('local.share.noRecipients')}</p>
  }
  return (
    <form onSubmit={submit} className="space-y-2">
      <label className="text-xs text-text-muted block" htmlFor="share-recipient">{t('local.share.recipient')}</label>
      <select
        id="share-recipient"
        value={recipient}
        onChange={(e) => setRecipient(e.target.value)}
        className="w-full px-3 py-2 rounded-lg text-sm bg-surface-secondary border border-default text-text-primary focus:border-green-500/50 focus:outline-none"
      >
        <option value="">{t('local.share.pickRecipient')}</option>
        {recipients.map((r) => (
          <option key={r.id} value={String(r.id)}>{r.username}</option>
        ))}
      </select>
      <label className="flex items-center gap-2 text-sm text-text-primary">
        <input type="checkbox" checked={canWrite} onChange={(e) => setCanWrite(e.target.checked)} />
        {t('local.share.allowEdit')}
      </label>
      <div className="flex justify-end">
        <button
          type="submit"
          disabled={busy || !recipient}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm font-medium bg-green-500/20 text-green-400 border border-green-500/40 hover:bg-green-500/30 disabled:opacity-50"
        >
          <UserPlus className="w-4 h-4" />
          {t('local.share.add')}
        </button>
      </div>
    </form>
  )
}

// ShareDialog lists the grants on one item of the caller's encrypted per-user
// space and adds/revokes them. Backend share error codes become translated text.
export function ShareDialog({ mount, entry, onClose }: Props) {
  const { t } = useTranslation()
  const errorText = useShareErrorText()
  const [grants, setGrants] = useState<LocalShare[]>([])
  const [recipients, setRecipients] = useState<ShareRecipient[]>([])
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [revoking, setRevoking] = useState('')
  const [error, setError] = useState('')
  const itemPath = entry?.path ?? ''

  useEffect(() => {
    if (!entry) return
    let cancelled = false
    setLoading(true)
    setError('')
    Promise.all([listItemShares(mount, itemPath), listShareRecipients(mount)])
      .then(([g, r]) => {
        if (cancelled) return
        setGrants(g)
        setRecipients(r)
      })
      .catch((e: unknown) => { if (!cancelled) setError(errorText(e)) })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
    // errorText is a fresh closure per render; t is stable enough for this load.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [entry, mount, itemPath])

  if (!entry) return null

  const add = async (recipientUserId: number, canWrite: boolean) => {
    setBusy(true)
    setError('')
    try {
      const created = await createShare({ mount, path: itemPath, recipientUserId, canWrite })
      setGrants((cur) => [...cur.filter((g) => g.id !== created.id), created])
    } catch (e: unknown) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (g: LocalShare) => {
    setRevoking(g.id)
    setError('')
    try {
      await revokeShare(g.id)
      setGrants((cur) => cur.filter((x) => x.id !== g.id))
    } catch (e: unknown) {
      setError(errorText(e))
    } finally {
      setRevoking('')
    }
  }

  return (
    <Sheet
      open
      onClose={onClose}
      size="md"
      title={t('local.share.title', { name: entry.name })}
      icon={<Share2 className="w-4 h-4 text-green-400 flex-shrink-0" />}
    >
      <div className="space-y-4">
        <p className="text-xs text-text-muted">{t('local.share.hint')}</p>
        {error && <p role="alert" className="text-xs text-red-400">{error}</p>}
        {loading ? (
          <p className="text-xs text-text-muted">{t('local.loading')}</p>
        ) : (
          <>
            <section className="space-y-2">
              <h3 className="text-xs uppercase tracking-wider text-text-muted">{t('local.share.current')}</h3>
              <GrantList grants={grants} onRevoke={(g) => void revoke(g)} busyId={revoking} />
            </section>
            <section className="space-y-2 border-t border-default pt-3">
              <h3 className="text-xs uppercase tracking-wider text-text-muted">{t('local.share.addTitle')}</h3>
              <AddShareForm recipients={recipients} busy={busy} onAdd={(id, w) => void add(id, w)} />
            </section>
          </>
        )}
        <div className="flex justify-end">
          <button
            type="button"
            onClick={onClose}
            className="px-3 py-1.5 rounded-lg text-sm text-text-secondary hover:bg-surface-tertiary"
          >
            {t('local.close')}
          </button>
        </div>
      </div>
    </Sheet>
  )
}
