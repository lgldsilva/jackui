import { useCallback, useEffect, useRef, useState } from 'react'
import {
  SearchResult,
  TorrentInfo,
  pickTorrentSource,
  favoriteAdd,
  favoriteRemoveBatch,
  favoriteSetFolderBatch,
  favoritesList,
} from '../../api/client'
import { useTranslation } from 'react-i18next'
import { notify, notifyError } from '../Toast'
import { isRevealHidden } from '../../lib/reveal'

/** One saved favorite of the playing torrent. folderId undefined = not known yet. */
type Saved = { name: string; folderId?: number | null }

// The (i) sheet's category values → the labels used as folder names.
const CATEGORY_LABELS: Record<string, string> = {
  movies: 'Movies', tv: 'TV', music: 'Music', games: 'Games',
  software: 'Software', adult: 'Adult', books: 'Books', other: 'Other',
}

export type PlayerFavorites = ReturnType<typeof useFavorites>

// Favorite state for the currently-playing torrent. The search card saves the
// result title and the player saves `info.name`, so one torrent may have several
// favorites: they are matched by infoHash (name as a fallback) and moved/removed
// together, under their stored names.
//
// Writes run one at a time, so a folder pick can never overtake the
// auto-favorite's own POST. A favorite behind the closed curtain is not listed
// and therefore reads as "not a favorite" — the server keeps it where it is.
export function useFavorites(info: TorrentInfo | null, result: SearchResult | null, overrideCategory: string | null = null) {
  const { t } = useTranslation()
  const [saved, setSavedState] = useState<Saved[]>([])
  const savedRef = useRef<Saved[]>([])
  const queue = useRef<Promise<void>>(Promise.resolve())
  const autoDone = useRef<string | null>(null)

  // Primitives, not `info`: the 2 s stats poll replaces that object.
  const infoHash = info?.infoHash?.toLowerCase() ?? ''
  const infoName = info?.name ?? ''
  const key = info ? `${infoHash}|${infoName}` : ''
  const keyRef = useRef(key)
  keyRef.current = key

  // Drops the update when the player moved on to another torrent meanwhile.
  const setSaved = useCallback((forKey: string, next: Saved[]) => {
    if (keyRef.current !== forKey) return
    savedRef.current = next
    setSavedState(next)
  }, [])

  const enqueue = useCallback((job: () => Promise<void>) => {
    queue.current = queue.current.then(job).catch(() => {})
    return queue.current
  }, [])

  const refresh = useCallback(() => enqueue(async () => {
    if (!key) return
    const reveal = isRevealHidden()
    const list = await favoritesList(reveal)
    if (isRevealHidden() !== reveal) return // the curtain flipped: its own refresh follows
    const mine = list.filter(f => (infoHash && f.infoHash?.toLowerCase() === infoHash) || f.name === infoName)
    setSaved(key, mine.map(({ name, folderId }) => ({ name, folderId })))
  }), [key, infoHash, infoName, enqueue, setSaved])

  useEffect(() => {
    savedRef.current = []
    setSavedState([])
    refresh()
  }, [refresh])

  // `result` can already be the next playlist item while `info` is still the
  // previous torrent: never mix the two.
  const own = result && (!result.infoHash || !info?.infoHash || result.infoHash.toLowerCase() === info.infoHash.toLowerCase())
    ? result : null
  const category = (overrideCategory && CATEGORY_LABELS[overrideCategory]) || own?.category || undefined

  const add = (reason: 'manual' | 'auto-5min', folder?: { id: number | null }) => {
    if (!info) return Promise.resolve()
    const { name, infoHash: hash } = info
    const bare = hash ? `magnet:?xt=urn:btih:${hash}` : ''
    // The result's own source carries trackers; the bare magnet is the fallback.
    const magnet = (reason === 'manual' && own && pickTorrentSource(own)) || bare
    setSaved(key, [{ name, folderId: folder?.id }])
    return enqueue(async () => {
      try {
        const res = await favoriteAdd({ name, infoHash: hash, magnet, reason, category, folder })
        if (res?.folderKept) notify(t('favorites.folderKept'), 'info')
      } catch (e) {
        setSaved(key, [])
        if (reason === 'manual') notifyError(e)
      }
    })
  }

  const remove = () => {
    const before = savedRef.current
    setSaved(key, [])
    return enqueue(async () => {
      try {
        const { failed } = await favoriteRemoveBatch(before.map(s => s.name))
        if (failed.length > 0) throw new Error(failed.join(', '))
      } catch (e) {
        setSaved(key, before)
        notifyError(e)
      }
    })
  }

  const setFolder = (id: number | null) => {
    const before = savedRef.current
    if (before.length === 0) return add('manual', { id })
    setSaved(key, before.map(s => ({ ...s, folderId: id })))
    return enqueue(async () => {
      try {
        const res = await favoriteSetFolderBatch(before.map(s => s.name), id)
        if (res.failed.length > 0) throw new Error(res.failed.join(', '))
        if (res.folderKept) notify(t('favorites.folderKept'), 'info')
      } catch (e) {
        setSaved(key, before)
        notifyError(e)
      }
    })
  }

  // Runs at most once per torrent: the caller asks on every tick past the
  // threshold, and a favorite the user just removed must not come back.
  const autoFavorite = () => {
    if (!info || autoDone.current === key) return
    autoDone.current = key
    void add('auto-5min')
  }

  return {
    isFavorite: saved.length > 0,
    folderId: saved[0]?.folderId ?? null,
    toggleFavorite: () => (savedRef.current.length > 0 ? remove() : add('manual')),
    autoFavorite,
    setFolder,
    refresh,
  }
}
