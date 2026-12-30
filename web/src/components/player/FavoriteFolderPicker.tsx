import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FavoriteFolder, folderCreate, folderList } from '../../api/client'
import { folderPathOptions } from '../../lib/favoritesTree'
import { isRevealHidden, useRevealHidden } from '../../lib/reveal'
import { ConfirmSelect } from '../ConfirmSelect'
import { notifyError } from '../Toast'
import type { PlayerFavorites } from './useFavorites'

const NEW = 'new'
const inputClass = 'min-w-0 bg-surface-tertiary text-text-primary text-xs rounded px-2 py-1 border border-strong'

// The field only exists after the user asked for it, so focusing it is expected.
const focusOnMount = (el: HTMLInputElement | null) => el?.focus()

// "Favorite folder" control of the (i) sheet: moves the playing torrent's
// favorite, favoriting it first when needed, and creates subfolders in place.
export function FavoriteFolderPicker({ favorites }: { readonly favorites: PlayerFavorites }) {
  const { t } = useTranslation()
  const { isFavorite, folderId, setFolder, refresh } = favorites
  const [reveal] = useRevealHidden()
  const [folders, setFolders] = useState<FavoriteFolder[]>([])
  const [newName, setNewName] = useState<string | null>(null)
  const [creating, setCreating] = useState(false)

  // Also after the favorite is saved: the server may have created its category
  // folder. Emptied first when the curtain flips, so nothing revealed lingers.
  useEffect(() => { setFolders([]) }, [reveal])
  useEffect(() => {
    let live = true
    refresh()
      .then(() => folderList(reveal))
      .then(list => { if (live && isRevealHidden() === reveal) setFolders(list) })
      .catch(() => {})
    return () => { live = false }
  }, [reveal, isFavorite, refresh])

  const options = folderPathOptions(folders)
  const current = options.some(o => o.id === folderId) ? folderId : null

  const create = async () => {
    const name = newName?.trim()
    if (!name || creating) return
    setCreating(true)
    try {
      const folder = await folderCreate(name, current)
      setFolders(list => [...list, folder])
      setNewName(null)
      await setFolder(folder.id)
    } catch (e) {
      notifyError(e)
    } finally {
      setCreating(false)
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <ConfirmSelect
        className={`${inputClass} max-w-full`}
        label={t('player.modal.info.favoriteFolder')}
        confirmLabel={t('favorites.moveConfirm')}
        value={newName === null ? String(current ?? '') : NEW}
        instant={NEW}
        onConfirm={v => {
          setNewName(v === NEW ? '' : null)
          if (v !== NEW) void setFolder(v === '' ? null : Number(v))
        }}
      >
        <option value="">{t('favorites.rootNoFolder')}</option>
        {options.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}
        <option value={NEW}>{t('favorites.newSubfolder')}</option>
      </ConfirmSelect>
      {newName !== null && (
        <form className="flex items-center gap-1.5 min-w-0" onSubmit={e => { e.preventDefault(); void create() }}>
          <input
            ref={focusOnMount}
            className={inputClass}
            value={newName}
            onChange={e => setNewName(e.target.value)}
            placeholder={t('favorites.folderNamePlaceholder')}
            aria-label={t('favorites.folderNamePlaceholder')}
          />
          <button type="submit" disabled={creating || !newName.trim()} className={`${inputClass} disabled:opacity-50`}>
            {t('favorites.createFolder')}
          </button>
        </form>
      )}
    </div>
  )
}
