import { useCallback, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronLeft, Folder, FolderOpen, Play } from 'lucide-react'
import { useAuth } from '../../auth/AuthContext'
import { usePermissions } from '../../auth/permissions'
import {
  loadShares, privateMounts, revokeShare, shareFolder, sharedFiles, sharedMedia, type Share,
} from '../../api/folders'
import { useConfirm } from '../ConfirmDialog'
import { FolderLoad, fieldClass } from './FolderLoad'
import { CommonFolders } from './CommonFolders'

export function FolderAccess() {
  const { user, isAdmin } = useAuth()
  const { loading, view, can } = usePermissions()
  if (loading || !view?.active || !user) return null
  return (
    <div key={user.id} className="contents">
      {isAdmin && can('admin') && <CommonFolders />}
      {(can('share') || can('play')) && <FolderRules />}
    </div>
  )
}

export function FolderRules() {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const [revision, setRevision] = useState(0)
  return (
    <section className="card flex flex-col gap-3 text-sm" aria-labelledby="shared-folders">
      <h2 id="shared-folders" className="text-lg font-semibold flex gap-2 items-center">
        <FolderOpen className="w-5 h-5" aria-hidden /> {t('folders.shared')}
      </h2>
      {can('share') && can('play') && <FolderLoad load={privateMounts}>
        {mounts => <ShareForm mounts={mounts} onCreated={() => setRevision(n => n + 1)} />}
      </FolderLoad>}
      <FolderLoad key={revision} load={loadShares}>
        {(shares, reload) => <ShareList shares={shares} reload={reload} />}
      </FolderLoad>
    </section>
  )
}

function ShareForm({ mounts, onCreated }: Readonly<{ mounts: string[]; onCreated: () => void }>) {
  const { t } = useTranslation()
  const [mount, setMount] = useState('')
  const [username, setUsername] = useState('')
  const [path, setPath] = useState('')
  const [status, setStatus] = useState<'busy' | 'created' | 'error'>()
  if (!mounts.length) return <p className="text-text-muted">{t('folders.no_private')}</p>
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setStatus('busy')
    try {
      await shareFolder({ mount, path, username: username.trim() })
      setUsername('')
      setPath('')
      setStatus('created')
      onCreated()
    } catch { setStatus('error') }
  }
  return (
    <form onSubmit={submit} onChange={() => setStatus(undefined)}>
      <p className="text-text-secondary">{t('folders.owner_hint')}</p>
      <fieldset disabled={status === 'busy'} className="grid gap-2 mt-2 sm:grid-cols-3">
        <label>{t('folders.library')}
          <select required value={mount} className={fieldClass} onChange={e => setMount(e.target.value)}>
            <option value="">—</option>
            {mounts.map(m => <option key={m}>{m}</option>)}
          </select>
        </label>
        <label>{t('folders.path')}
          <input required className={fieldClass} value={path} onChange={e => setPath(e.target.value)} />
        </label>
        <label>{t('folders.username')}
          <input required autoComplete="off" className={fieldClass} value={username} onChange={e => setUsername(e.target.value)} />
        </label>
        <button type="submit" className="btn-primary min-h-[44px] sm:justify-self-start" disabled={!username.trim() || !mount || !path.trim()}>
          {t('folders.create_share')}
        </button>
      </fieldset>
      {status === 'error' && <p role="alert" className="text-red-400">{t('folders.share_failed')}</p>}
      {status === 'created' && <p role="status">{t('folders.created')}</p>}
    </form>
  )
}

function ShareList({ shares, reload }: Readonly<{ shares: Share[]; reload: () => void }>) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const visible = shares.filter(s => s.incoming ? can('play') && s.actions.includes('list') : can('share'))
  const [open, setOpen] = useState<number>()
  return (
    <>
      <button type="button" className="min-h-[44px] underline self-start" onClick={reload}>{t('folders.refresh')}</button>
      {!visible.length && <p className="text-text-muted">{t('folders.none')}</p>}
      <ul className="divide-y divide-default">
        {visible.map(s => (
          <li key={s.id} className="py-2 break-words">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="min-w-0">
                {s.incoming ? t('folders.from', { name: s.username }) : t('folders.to', { name: s.username })}
                <strong className="block">{s.incoming ? s.path || s.mount : `${s.mount}/${s.path}`}</strong>
              </span>
              {s.incoming
                ? <button type="button" className="min-h-[44px] px-2 underline" aria-expanded={open === s.id}
                    onClick={() => setOpen(open === s.id ? undefined : s.id)}>
                    {open === s.id ? t('folders.close') : t('folders.open')}
                  </button>
                : <RevokeButton share={s} reload={reload} />}
            </div>
            {s.incoming && open === s.id && <SharedFiles endpoint={`/shares/${s.id}`} playable={s.actions.includes('play')} />}
          </li>
        ))}
      </ul>
    </>
  )
}

function RevokeButton({ share, reload }: Readonly<{ share: Share; reload: () => void }>) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const [status, setStatus] = useState<'busy' | 'error'>()
  const revoke = async () => {
    if (!await confirm({
      title: t('folders.revoke_title'),
      message: t('folders.revoke_hint', { name: share.username, path: `${share.mount}/${share.path}` }),
      confirmLabel: t('folders.revoke_confirm'),
    })) return
    setStatus('busy')
    try { await revokeShare(share.id); reload() } catch { setStatus('error') }
  }
  return (
    <>
      <button type="button" className="min-h-[44px] px-2 text-red-400" disabled={status === 'busy'} onClick={revoke}>
        {t('folders.revoke')}
      </button>
      {status === 'error' && <p role="alert">{t('folders.revoke_failed')}</p>}
    </>
  )
}

function SharedPlayer({ endpoint, path }: Readonly<{ endpoint: string; path: string }>) {
  const { t } = useTranslation()
  const load = useCallback(() => sharedMedia(endpoint, path), [endpoint, path])
  const [failed, setFailed] = useState(false)
  if (failed) return (
    <div role="alert" className="text-red-400">
      {t('folders.media_failed')}
      <button type="button" className="min-h-[44px] px-3 underline" onClick={() => setFailed(false)}>{t('folders.retry')}</button>
    </div>
  )
  return (
    <FolderLoad load={load}>
      {src => (
        <video aria-label={path} src={src} className="w-full max-h-[55vh] rounded-lg bg-black" playsInline
          controls controlsList="nodownload" onError={() => setFailed(true)}>
          <track kind="captions" label={t('player.video.captionsTrackLabel')} />
        </video>
      )}
    </FolderLoad>
  )
}

export function SharedFiles({ endpoint, playable = true }: Readonly<{ endpoint: string; playable?: boolean }>) {
  const { t } = useTranslation()
  const [path, setPath] = useState('')
  const [media, setMedia] = useState('')
  const load = useCallback(() => sharedFiles(endpoint, path), [endpoint, path])
  const navigate = (next: string) => { setMedia(''); setPath(next) }
  return (
    <div className="bg-surface rounded-lg p-3">
      {path && (
        <button type="button" className="flex items-center min-h-[44px] text-left" onClick={() => navigate(path.split('/').slice(0, -1).join('/'))}>
          <ChevronLeft className="w-5 h-5 shrink-0" aria-hidden /> {t('folders.back')} · {path}
        </button>
      )}
      {playable && media && <SharedPlayer key={media} endpoint={endpoint} path={media} />}
      <FolderLoad key={path} load={load}>
        {entries => !entries.length ? <p>{t('folders.empty')}</p> : entries.map(entry => {
          const child = path ? `${path}/${entry.name}` : entry.name
          const Icon = entry.isDir ? Folder : Play
          if (!entry.isDir && !(playable && entry.isPlayable)) return <p key={child} className="py-2 text-text-muted">{entry.name}</p>
          return (
            <button key={child} type="button" className="flex w-full min-h-[44px] items-center gap-2 text-left hover:underline"
              onClick={() => entry.isDir ? navigate(child) : setMedia(child)}>
              <Icon className="w-4 h-4 shrink-0" aria-hidden /> {entry.name}
            </button>
          )
        })}
      </FolderLoad>
    </div>
  )
}
