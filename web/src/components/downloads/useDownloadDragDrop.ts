import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useToast } from '../Toast'
import { SearchResult, streamAdd, streamAddTorrentFile, TorrentInfo } from '../../api/client'
import { MAX_INCOMING_SOURCES, parseDrop } from '../../lib/incomingTorrent'
import { isEditable } from '../../lib/incomingQueue'

// Marks a drag that started in this page (a link, selected text) so it is never
// read as something to add.
const INTERNAL_DRAG = 'application/x-jackui-internal'
const isInternal = (e: React.DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes(INTERNAL_DRAG)

// A link stays a link so an external client gets the real .torrent; the
// internal queue goes by info hash, whose metainfo the server just cached.
function toResult(info: TorrentInfo, source?: string): SearchResult {
  const link = source && !source.startsWith('magnet:') ? source : ''
  return {
    title: info.name, tracker: '', categoryId: 0, category: '', size: info.totalSize,
    seeders: info.seeders || 0, leechers: info.peers || 0, age: '',
    magnetUri: link ? '' : source ?? `magnet:?xt=urn:btih:${info.infoHash}`,
    link, infoHash: info.infoHash, publishDate: '',
  }
}

// useDownloadDragDrop — page-level drag & drop of .torrent files, magnets and
// http(s) links. One item resolves to a SearchResult and opens the DownloadModal
// (via setDownloadTarget); several open AddTorrentModal.
export function useDownloadDragDrop({ allowed, setLoading, setDownloadTarget, openAdd }: {
  readonly allowed: boolean
  readonly setLoading: (v: boolean) => void
  readonly setDownloadTarget: (r: SearchResult) => void
  readonly openAdd: (files: File[] | null, sources: readonly string[]) => void
}) {
  const { notify, notifyError } = useToast()
  const { t } = useTranslation()
  const [isDragging, setIsDragging] = useState(false)
  const dragCounter = useRef(0)

  const claim = (e: React.DragEvent) => {
    e.preventDefault()
    e.stopPropagation()
  }

  const onDragEnter = (e: React.DragEvent) => {
    claim(e)
    dragCounter.current++
    if (allowed && !isInternal(e) && (e.dataTransfer?.items?.length ?? 0) > 0) setIsDragging(true)
  }

  const onDragLeave = (e: React.DragEvent) => {
    claim(e)
    dragCounter.current--
    if (dragCounter.current === 0) setIsDragging(false)
  }

  const openSingle = async (file: File | undefined, source: string | undefined) => {
    setLoading(true)
    try {
      const info = file ? await streamAddTorrentFile(file) : await streamAdd(source ?? '')
      setDownloadTarget(toResult(info, source))
    } catch (err: unknown) {
      notifyError(err)
    } finally {
      setLoading(false)
    }
  }

  const addDropped = (files: File[], sources: readonly string[]) => {
    const torrents = files.filter(f => f.name.toLowerCase().endsWith('.torrent'))
    const total = torrents.length + sources.length
    if (total === 0) {
      notify(t('downloads.page.dropOnlyTorrentOrMagnet'), 'error')
      return
    }
    const skipped = files.length - torrents.length
    if (skipped > 0) notify(t('incoming.skippedFiles', { count: skipped }), 'error')
    if (total === 1) void openSingle(torrents[0], sources[0])
    else openAdd(torrents.length > 0 ? torrents : null, sources)
  }

  const onDrop = (e: React.DragEvent) => {
    setIsDragging(false)
    dragCounter.current = 0
    const internal = isInternal(e)
    const files = Array.from(e.dataTransfer.files ?? [])
    const { sources, truncated } = parseDrop(e.dataTransfer, files.length > 0)
    // Plain text dropped on a field is the browser's to insert.
    if (isEditable(e.target) && files.length === 0 && (internal || sources.length === 0)) return
    claim(e)
    if (internal) return
    if (!allowed) { notify(t('incoming.readOnly'), 'error'); return }
    if (truncated) notify(t('incoming.truncated', { max: MAX_INCOMING_SOURCES }), 'error')
    addDropped(files, sources)
  }

  return {
    isDragging,
    dropHandlers: {
      onDragStart: (e: React.DragEvent) => { e.dataTransfer?.setData(INTERNAL_DRAG, '1') },
      onDragEnter, onDragLeave, onDragOver: claim, onDrop,
    },
  }
}
