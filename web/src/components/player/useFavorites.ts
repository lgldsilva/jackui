import { useCallback, useEffect, useRef, useState } from 'react'
import {
  SearchResult,
  StreamFavorite,
  TorrentInfo,
  pickTorrentSource,
  favoriteAdd,
  favoriteRemoveBatch,
  favoriteSetFolderBatch,
  favoritesList,
} from '../../api/client'
import { useTranslation } from 'react-i18next'
import { notify, notifyError } from '../Toast'
import { isRevealHidden, useRevealHidden } from '../../lib/reveal'

/** One saved favorite of the playing torrent. folderId undefined = not known yet. */
type Saved = { stored: Stored; folderId?: number | null }
/** The name to act on, shared by every state derived from one save: the server
 * picks it, and it is undefined after a save that failed. */
type Stored = { name?: string }

const namesOf = (saved: Saved[]) => saved.flatMap(s => s.stored.name ?? [])

/** Another torrent may have the same name: that decides only when one of the two
 * has no hash. */
function isOf(f: StreamFavorite, infoHash: string, name: string) {
  const hash = f.infoHash?.toLowerCase() // the server also reads it from the magnet
  return infoHash && hash ? hash === infoHash : f.name === name
}

// The (i) sheet's category values → the labels used as folder names.
const CATEGORY_LABELS: Record<string, string> = {
  movies: 'Movies', tv: 'TV', music: 'Music', games: 'Games',
  software: 'Software', adult: 'Adult', books: 'Books', other: 'Other',
}

export type PlayerFavorites = ReturnType<typeof useFavorites>

// Favorite state for the currently-playing torrent. The search card saves the
// result title and the player saves `info.name`, so one torrent may have several
// favorites: they are matched by infoHash (name only when a hash is missing) and moved/removed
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
  // Torrents the auto-favorite is done with: it ran, or the user removed them.
  const autoDone = useRef(new Set<string>())
  // Bumped by every action, so an older read or failure can tell it is stale.
  const generation = useRef(0)
  const [reveal] = useRevealHidden()

  // Primitives, not `info`: the 2 s stats poll replaces that object.
  const infoHash = info?.infoHash?.toLowerCase() ?? ''
  const infoName = info?.name ?? ''
  const key = info ? `${infoHash}|${infoName}` : ''
  const autoKey = infoHash || infoName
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

  const refresh = useCallback(() => {
    const asked = generation.current // when asked, not when run: a queued read is stale too
    return enqueue(async () => {
      if (!key) return
      const list = await favoritesList(isRevealHidden())
      if (generation.current !== asked) return
      const mine = list.filter(f => isOf(f, infoHash, infoName))
      setSaved(key, mine.map(({ name, folderId }) => ({ stored: { name }, folderId })))
    })
  }, [key, infoHash, infoName, enqueue, setSaved])

  // On another torrent or a curtain flip: nothing known before may linger.
  useEffect(() => {
    generation.current++
    savedRef.current = []
    setSavedState([])
    void refresh()
  }, [refresh, reveal])

  // Applies an action's outcome right away; the returned undo puts the previous
  // state back (unless something newer happened) and reloads the truth.
  const applyNow = (next: Saved[]) => {
    const before = savedRef.current
    const mine = ++generation.current
    setSaved(key, next)
    return () => {
      if (generation.current === mine) setSaved(key, before)
      void refresh()
    }
  }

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
    const stored: Stored = { name }
    const undo = applyNow([{ stored, folderId: folder?.id }])
    return enqueue(async () => {
      try {
        const res = await favoriteAdd({ name, infoHash: hash, magnet, reason, category, folder })
        if (res?.name) stored.name = res.name
        if (res?.folderKept) notify(t('favorites.folderKept'), 'info')
      } catch (e) {
        stored.name = undefined // whoever has that name is another torrent
        undo()
        if (reason === 'manual') notifyError(e)
      }
    })
  }

  // Every one of them is this torrent's, or was when listed.
  const hashesOf = (names: string[]) => Object.fromEntries(names.map(n => [n, infoHash]))

  const remove = () => {
    const before = savedRef.current
    autoDone.current.add(autoKey)
    const undo = applyNow([])
    return enqueue(async () => {
      try {
        const names = namesOf(before)
        if (names.length === 0) return
        const { failed } = await favoriteRemoveBatch(names, hashesOf(names))
        if (failed.length > 0) throw new Error(failed.join(', '))
      } catch (e) {
        undo()
        notifyError(e)
      }
    })
  }

  const setFolder = (id: number | null) => {
    // Called after an await (the new folder's creation): the video may have changed.
    if (keyRef.current !== key) return Promise.resolve()
    const before = savedRef.current
    if (before.length === 0) return add('manual', { id })
    const undo = applyNow(before.map(s => ({ ...s, folderId: id })))
    return enqueue(async () => {
      const names = namesOf(before)
      if (names.length === 0) { undo(); return }
      try {
        const res = await favoriteSetFolderBatch(names, id, hashesOf(names))
        if (res.failed.length > 0) throw new Error(res.failed.join(', '))
        if (res.folderKept) notify(t('favorites.folderKept'), 'info')
      } catch (e) {
        undo()
        notifyError(e)
      }
    })
  }

  // Runs at most once per torrent: the caller asks on every tick past the
  // threshold, and a favorite the user just removed must not come back.
  const autoFavorite = () => {
    if (!info || autoDone.current.has(autoKey)) return
    autoDone.current.add(autoKey)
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
