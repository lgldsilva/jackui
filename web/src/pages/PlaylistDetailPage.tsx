import { useState, useEffect } from 'react'
import { Link, useParams, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, Loader2, Play, Trash2, ListMusic, Check, Pencil, GripVertical, ChevronUp, ChevronDown } from 'lucide-react'
import {
  playlistsGet, playlistsUpdate, playlistsRemoveItem, playlistsReorderItem,
  Playlist, PlaylistItem,
} from '../api/client'
import NavHeader from '../components/NavHeader'
import { usePlayer } from '../components/PlayerProvider'
import { playHref } from '../lib/cardNav'
import { PlayLink } from '../components/PlayLink'
import { notifyError } from '../components/Toast'
import { useLatestRequest } from '../lib/useLatestRequest'

const ITEM_TITLE_CLASS = 'text-sm text-text-primary group-hover:text-green-400 transition-colors text-left font-medium truncate block w-full rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-green-500'
const ITEM_PLAY_CLASS = 'flex items-center justify-center min-w-[44px] min-h-[44px] sm:min-w-0 sm:min-h-0 sm:p-1 text-green-400 hover:text-green-500 dark:hover:text-green-300 flex-shrink-0'

// itemHref is the player deep-link of a playlist item. Opened in a fresh tab it
// restores the whole playlist from the persisted snapshot when this item is in
// it; otherwise it plays the item alone with its magnet + title.
function itemHref(it: PlaylistItem): string {
  return playHref(it.infoHash, it.fileIndex, undefined, { magnet: it.magnet, name: it.title })
}

export default function PlaylistDetailPage() {
  const { id } = useParams<{ id: string }>()
  const nav = useNavigate()
  const playlistID = Number.parseInt(id || '0', 10)

  const [playlist, setPlaylist] = useState<Playlist | null>(null)
  const [items, setItems] = useState<PlaylistItem[]>([])
  const [loading, setLoading] = useState(true)
  const [editing, setEditing] = useState(false)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const { playPlaylist } = usePlayer()
  const { t } = useTranslation()

  const startAt = (idx: number) => {
    if (!playlist || items.length === 0) return
    // expand=true: playing the playlist opens the player MAXIMIZED (not the dock), same
    // as local-file play — the user clicked to see the full experience.
    playPlaylist(playlist.name, items, idx, true)
  }

  // Navigating between playlists: a slow response for the previous id must
  // not replace the current one.
  const loadReq = useLatestRequest()
  const load = async () => {
    const isLatest = loadReq.begin()
    if (!playlistID) {
      // Non-numeric :id — nothing to fetch; fall through to "not found".
      setPlaylist(null)
      setLoading(false)
      return
    }
    setLoading(true)
    try {
      const { playlist: p, items: its } = await playlistsGet(playlistID)
      if (!isLatest()) return
      setPlaylist(p)
      setItems(its || [])
      setName(p.name)
      setDescription(p.description || '')
    } catch (err) {
      if (isLatest()) notifyError(err)
    } finally {
      if (isLatest()) setLoading(false)
    }
  }

  useEffect(() => { load() }, [playlistID])

  const saveMeta = async () => {
    if (!playlist) return
    try {
      await playlistsUpdate(playlist.id, name, description)
      setPlaylist({ ...playlist, name, description })
      setEditing(false)
    } catch (err) { notifyError(err) }
  }

  const removeItem = async (it: PlaylistItem) => {
    if (!playlist) return
    try {
      await playlistsRemoveItem(playlist.id, it.id)
      setItems(prev => prev.filter(x => x.id !== it.id).map((x, i) => ({ ...x, position: i })))
    } catch (err) { notifyError(err) }
  }

  const [dragIdx, setDragIdx] = useState<number | null>(null)

  // Drag-to-reorder: reorder optimistically, persist via PATCH, roll back from
  // the server on failure. `to` is the destination index — the backend's
  // Reorder takes the same 0-based position.
  const handleReorderDrop = async (to: number) => {
    const from = dragIdx
    setDragIdx(null)
    await moveTo(from, to)
  }

  // Reorder core (shared by drag-drop and the mobile ↑/↓ buttons):
  // moves optimistically, persists via PATCH, rolls back on error.
  const moveTo = async (from: number | null, to: number) => {
    if (from === null || from === to || !playlist) return
    if (to < 0 || to >= items.length) return
    const reordered = [...items]
    const [moved] = reordered.splice(from, 1)
    reordered.splice(to, 0, moved)
    setItems(reordered.map((x, i) => ({ ...x, position: i })))
    try {
      await playlistsReorderItem(playlist.id, moved.id, to)
    } catch (err) {
      notifyError(err)
      load()
    }
  }


  let mainContent: React.ReactNode
  if (loading) {
    mainContent = <div className="flex justify-center py-20"><Loader2 className="w-8 h-8 animate-spin text-text-muted" /></div>
  } else if (playlist) {
    mainContent = (
      <>
        <div className="card flex flex-col gap-3">
          {editing ? (
            <>
              <input
                type="text"
                value={name}
                onChange={e => setName(e.target.value)}
                className="input-field text-lg font-semibold"
              />
              <textarea
                value={description}
                onChange={e => setDescription(e.target.value)}
                placeholder={t('playlists.description_placeholder')}
                rows={2}
                className="input-field text-sm"
              />
              <div className="flex gap-2">
                <button onClick={() => { void saveMeta() }} className="btn-primary flex items-center gap-1.5">
                  <Check className="w-4 h-4" /> {t('playlists.save')}
                </button>
                <button onClick={() => { setEditing(false); setName(playlist.name); setDescription(playlist.description) }} className="btn-secondary">
                  {t('playlists.cancel')}
                </button>
              </div>
            </>
          ) : (
            <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
              <div className="flex items-start gap-2 min-w-0">
                <ListMusic className="w-5 h-5 text-blue-400 mt-0.5 flex-shrink-0" />
                <div className="min-w-0">
                  <h2 className="text-lg font-semibold text-text-primary">{playlist.name}</h2>
                  {playlist.description && (
                    <p className="text-sm text-text-secondary mt-1">{playlist.description}</p>
                  )}
                </div>
              </div>
              <div className="flex items-center gap-2 flex-shrink-0">
                {items.length > 0 && (
                  <button onClick={() => startAt(0)} className="btn-primary flex items-center gap-1.5" title={t('player.playAll')}>
                    <Play className="w-4 h-4" /> {t('player.playAll')}
                  </button>
                )}
                <button onClick={() => setEditing(true)} className="btn-secondary flex items-center gap-1.5">
                  <Pencil className="w-4 h-4" /> {t('playlists.edit')}
                </button>
              </div>
            </div>
          )}
        </div>

        {items.length === 0 ? (
          <div className="card flex flex-col items-center justify-center gap-3 py-16 text-text-muted">
            <ListMusic className="w-12 h-12 text-text-muted" />
            <p className="text-base font-medium text-text-secondary">{t('playlists.empty_playlist')}</p>
            <p className="text-xs mt-2">{t('playlists.empty_playlist_hint')}</p>
          </div>
        ) : (
          <div className="flex flex-col gap-1.5">
            {items.map((it, idx) => (
              <div
                key={it.id}
                draggable
                onDragStart={() => setDragIdx(idx)}
                onDragOver={(e) => e.preventDefault()}
                onDrop={() => handleReorderDrop(idx)}
                onDragEnd={() => setDragIdx(null)}
                className={`card flex items-center gap-3 py-2.5 px-3 hover:bg-surface-secondary/60 transition-colors group w-full text-left ${dragIdx === idx ? 'opacity-50' : ''}`}
              >
                {/* ↑/↓ — reorder by touch on mobile (the drag handle is poor on
                    touch). On desktop the usual GripVertical handle stays. */}
                <div className="md:hidden flex flex-col flex-shrink-0">
                  <button
                    onClick={(e) => { e.stopPropagation(); moveTo(idx, idx - 1) }}
                    disabled={idx === 0}
                    title={t('playlists.move_up')}
                    aria-label={t('playlists.move_up')}
                    className="flex items-center justify-center w-11 h-[22px] text-text-secondary hover:text-text-primary disabled:opacity-30 disabled:hover:text-text-secondary"
                  >
                    <ChevronUp className="w-4 h-4" />
                  </button>
                  <button
                    onClick={(e) => { e.stopPropagation(); moveTo(idx, idx + 1) }}
                    disabled={idx === items.length - 1}
                    title={t('playlists.move_down')}
                    aria-label={t('playlists.move_down')}
                    className="flex items-center justify-center w-11 h-[22px] text-text-secondary hover:text-text-primary disabled:opacity-30 disabled:hover:text-text-secondary"
                  >
                    <ChevronDown className="w-4 h-4" />
                  </button>
                </div>
                <GripVertical className="hidden md:block w-4 h-4 text-text-muted flex-shrink-0 cursor-grab active:cursor-grabbing" />
                <div className="flex-1 min-w-0">
                  {/* The row is a static container (drag & drop only); the primary
                      action lives on this title button (plain → startAt;
                      ctrl/middle → new tab via newTabProps). This way the sibling
                      buttons (↑/↓, Play, Trash) never end up nested inside
                      another interactive. */}
                  {it.infoHash ? (
                    <PlayLink
                      href={itemHref(it)}
                      onPlay={() => startAt(idx)}
                      chooserTitle={it.title}
                      className={ITEM_TITLE_CLASS}
                      title={it.title}
                    >
                      {idx + 1}. {it.title}
                    </PlayLink>
                  ) : (
                    <button type="button" onClick={() => startAt(idx)} className={ITEM_TITLE_CLASS} title={it.title}>
                      {idx + 1}. {it.title}
                    </button>
                  )}
                  {it.infoHash && (
                    <p className="text-[10px] text-text-muted mt-0.5 font-mono">
                      {it.infoHash.slice(0, 16)}...
                    </p>
                  )}
                </div>
                {it.infoHash ? (
                  <PlayLink
                    href={itemHref(it)}
                    onPlay={() => startAt(idx)}
                    stopPropagation
                    chooserTitle={it.title}
                    title={t('playlists.play_from_here')}
                    aria-label={t('playlists.play_from_here')}
                    className={ITEM_PLAY_CLASS}
                  >
                    <Play className="w-4 h-4" />
                  </PlayLink>
                ) : (
                  <button
                    onClick={(e) => { e.stopPropagation(); startAt(idx) }}
                    title={t('playlists.play_from_here')}
                    aria-label={t('playlists.play_from_here')}
                    className={ITEM_PLAY_CLASS}
                  >
                    <Play className="w-4 h-4" />
                  </button>
                )}
                <button
                  onClick={(e) => { e.stopPropagation(); void removeItem(it) }}
                  title={t('playlists.remove_item')}
                  aria-label={t('playlists.remove_item')}
                  className="flex items-center justify-center min-w-[44px] min-h-[44px] sm:min-w-0 sm:min-h-0 sm:p-1 text-text-muted hover:text-red-400 flex-shrink-0 max-sm:opacity-100 opacity-0 group-hover:opacity-100 transition-opacity"
                >
                  <Trash2 className="w-4 h-4" />
                </button>
              </div>
            ))}
          </div>
        )}
      </>
    )
  } else {
    mainContent = (
      <div className="text-center py-20 text-text-muted">
        <p>{t('playlists.not_found')}</p>
        <Link to="/playlists" className="text-green-400 mt-2 inline-block">{t('playlists.back')}</Link>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-surface flex flex-col">
      <NavHeader />

      <main id="main-content" tabIndex={-1} className="flex-1 max-w-7xl 2xl:max-w-[min(95vw,1600px)] mx-auto w-full px-4 py-6 flex flex-col gap-4">
        {/* Back at the top of the content. It used to go in NavHeader's rightExtra, which
            on desktop (sidebar) lands at the menu's footer — a bad/lost position.
            Here it stays in the page's natural flow, above the playlist header. */}
        <button
          onClick={() => nav('/playlists')}
          className="self-start flex items-center gap-1.5 text-sm text-text-secondary hover:text-text-primary transition-colors"
          title={t('playlists.back_to_playlists')}
        >
          <ArrowLeft className="w-4 h-4" />
          {t('playlists.back_to_playlists')}
        </button>
        {mainContent}
      </main>

    </div>
  )
}
