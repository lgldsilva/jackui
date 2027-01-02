import { useEffect, useState } from 'react'
import { useTranslation, Trans } from 'react-i18next'
import { ArrowUpCircle, Folder, Loader2, ChevronRight, Plus, FolderOpen, Home, HardDrive, Sparkles, ArrowRight } from 'lucide-react'
import { LocalEntry, downloadPromoteBrowse, localPromote, fetchPromoteDestinations, PromoteDestination, localPromotePreview, PromotePreviewEntry } from '../api/client'
import { Sheet } from './Sheet'
import { useTrackedJobs } from '../lib/transfers'
import FileProgressBar from './FileProgressBar'

type Props = {
  readonly mount: string
  // The files to promote. Empty = closed. One = single promote; many = batch —
  // the destination + "rename via AI" choice is made ONCE and applied to all,
  // in a single backend call (no more one-modal-per-file queue).
  readonly entries: readonly LocalEntry[]
  readonly onClose: () => void
  readonly onPromoted: () => void
}

/**
 * SHARED_DIR subfolder browser + destination selector + promote actions for
 * local files — single OR batch (one call for N files, destination and AI
 * rename chosen a single time).
 */
export default function LocalPromoteModal(props: Props) {
  if (props.entries.length === 0) return null
  // One for each batch: what was chosen for the last one, the AI above all, is not for this.
  return <PromoteBatch key={props.entries.map(e => e.path).join('|')} {...props} />
}

function PromoteBatch({ mount, entries, onClose, onPromoted }: Props) {
  const { t } = useTranslation()
  const [dests, setDests] = useState<PromoteDestination[]>([])
  const [selectedBase, setSelectedBase] = useState('')
  const [path, setPath] = useState('')
  const [dirs, setDirs] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [newFolder, setNewFolder] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [renameIA, setRenameIA] = useState(false)
  const [previews, setPreviews] = useState<PromotePreviewEntry[]>([])
  const [previewLoading, setPreviewLoading] = useState(false)
  const { start: startTracking, jobs: promoteJobs, bump } = useTrackedJobs('promote')

  const open = entries.length > 0
  const primary = entries[0] ?? null
  const count = entries.length
  // Stable identity of the current selection — drives the reset/preview effects
  // without re-firing on every render (entries is a new array each render).
  const batchKey = entries.map(e => e.path).join('|')
  const paths = entries.map(e => e.path)

  const finalTarget = (() => {
    const trimmed = newFolder.trim()
    if (!trimmed) return path
    return path ? `${path}/${trimmed}` : trimmed
  })()

  useEffect(() => {
    if (!open) return
    fetchPromoteDestinations().then(setDests).catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [batchKey])

  useEffect(() => {
    if (!open) return
    setLoading(true)
    setError('')
    downloadPromoteBrowse(path, selectedBase || undefined)
      .then(r => setDirs(r.dirs))
      .catch(e => setError(e?.response?.data?.error || e.message || t('local.promote.listError')))
      .finally(() => setLoading(false))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path, batchKey, selectedBase])

  // AI rename preview — for ALL selected files at once. Cancels in flight when
  // the selection/target changes so a slow preview can't overwrite a newer one.
  useEffect(() => {
    if (!open || !renameIA || !primary) {
      setPreviews([])
      return
    }
    let cancelled = false
    setPreviewLoading(true)
    setError('')
    localPromotePreview(mount, primary.path, finalTarget, selectedBase || undefined, paths)
      .then(r => { if (!cancelled) setPreviews(r.previews) })
      .catch(e => { if (!cancelled) setError(e?.response?.data?.error || e.message || t('local.promote.previewError')) })
      .finally(() => { if (!cancelled) setPreviewLoading(false) })
    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [renameIA, batchKey, finalTarget, selectedBase, mount])

  useEffect(() => {
    if (open) {
      setSelectedBase('')
      setPath('')
      setNewFolder('')
      setRenameIA(false)
      setPreviews([])
      setError('')
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [batchKey])

  if (!open || !primary) return null

  const currentDest = dests.find(d => d.path === selectedBase) || dests[0]
  const destLabel = currentDest?.name || t('local.promote.libraryDefault')

  const handlePromote = async () => {
    setSubmitting(true)
    startTracking() // snapshot + starts tracking the promote job in the panel
    // Promote is synchronous on the backend; these bumps catch the in-flight job early
    // so the bar below shows up during the copy (not only at the end).
    const t1 = setTimeout(bump, 400)
    const t2 = setTimeout(bump, 1200)
    try {
      const r = await localPromote(mount, primary.path, finalTarget, selectedBase || undefined, renameIA, paths)
      if (r.failed > 0) {
        // Partial success: keep the modal open with a summary; refresh so the
        // ones that did move disappear from the list.
        setError(t('local.promote.partialResult', { moved: r.moved, total: count, failed: r.failed }))
        onPromoted()
      } else {
        onPromoted()
        onClose()
      }
    } catch (e: any) {
      setError(e?.response?.data?.error || e.message || t('local.promote.promoteError'))
    } finally {
      clearTimeout(t1)
      clearTimeout(t2)
      setSubmitting(false)
    }
  }

  const breadcrumb = path.split('/').filter(Boolean)

  return (
    <Sheet
      open
      onClose={onClose}
      size="lg"
      title={count > 1 ? t('local.promote.titleMulti', { count }) : t('local.promote.titleSingle')}
      icon={<ArrowUpCircle className="w-4 h-4 text-cyan-400 flex-shrink-0" />}
      footer={
        <div className="flex items-center gap-2 justify-end">
          <button
            onClick={onClose}
            disabled={submitting}
            className="text-sm text-text-secondary hover:text-text-primary px-3 py-1.5 rounded"
          >
            {t('local.cancel')}
          </button>
          <button
            onClick={handlePromote}
            disabled={submitting || previewLoading}
            className="flex items-center gap-2 text-sm bg-cyan-500/20 hover:bg-cyan-500/30 disabled:opacity-50 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30 px-4 py-1.5 rounded transition-colors"
          >
            {submitting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <ArrowUpCircle className="w-3.5 h-3.5" />}
            {count > 1 ? t('local.promote.promoteBtnCount', { count }) : t('local.promote.promoteBtn')}
          </button>
        </div>
      }
    >
      <>
        <div className="-mx-4 -mt-4 px-4 py-2.5 border-b border-default bg-surface/40">
          {count > 1 ? (
            <p className="text-xs text-text-secondary">
              <Trans i18nKey="local.promote.selectedSameDest" values={{ count }} components={{ b: <span className="text-text-primary font-semibold" /> }} />
            </p>
          ) : (
            <p className="text-xs text-text-secondary truncate" title={primary.name}>
              <Trans i18nKey="local.promote.sourceLabel" values={{ name: primary.name }} components={{ mono: <span className="text-text-primary font-mono" /> }} />
            </p>
          )}
        </div>

        {/* Live promotion progress (same component as the Transfers dock). */}
        {submitting && promoteJobs.length > 0 && (
          <div className="flex flex-col gap-3 border border-amber-500/30 bg-amber-500/5 rounded-lg p-3">
            {promoteJobs.map(j => (
              <FileProgressBar
                key={j.id}
                label={j.label}
                status={j.status}
                filesDone={j.filesDone}
                filesTotal={j.filesTotal}
                bytesDone={j.bytesDone}
                bytesTotal={j.bytesTotal}
                ratePerSec={j.ratePerSec}
                etaSeconds={j.etaSeconds}
                progress={j.progress}
                error={j.error}
              />
            ))}
          </div>
        )}

        {/* Seletor de destino */}
        {dests.length > 1 && (
          <div className="-mx-4 px-4 py-2 border-b border-default flex items-center gap-2 flex-wrap text-sm">
            <HardDrive className="w-4 h-4 text-text-muted flex-shrink-0" />
            {dests.map(d => (
              <button
                key={d.path}
                onClick={() => { setSelectedBase(d.path); setPath('') }}
                className={`px-3 py-1 rounded-full text-xs font-medium transition-colors ${
                  selectedBase === d.path || (!selectedBase && d === dests[0])
                    ? 'bg-cyan-500/20 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30'
                    : 'bg-surface-tertiary text-text-secondary border border-strong hover:bg-surface-tertiary'
                }`}
              >
                {d.name}
              </button>
            ))}
          </div>
        )}

        <div className="-mx-4 px-4 py-2 border-b border-default flex items-center gap-1 flex-wrap text-sm text-text-primary">
          <button
            onClick={() => setPath('')}
            className={`flex items-center gap-1 px-2 py-0.5 rounded ${path === '' ? 'bg-cyan-500/20 text-cyan-700 dark:text-cyan-300' : 'hover:bg-surface-tertiary'}`}
          >
            <Home className="w-3.5 h-3.5" /> {destLabel}
          </button>
          {breadcrumb.map((seg, i) => (
            <span key={`${i}-${seg}`} className="flex items-center gap-1">
              <ChevronRight className="w-3 h-3 text-text-muted" />
              <button
                onClick={() => setPath(breadcrumb.slice(0, i + 1).join('/'))}
                className={`px-2 py-0.5 rounded ${i === breadcrumb.length - 1 ? 'bg-cyan-500/20 text-cyan-700 dark:text-cyan-300' : 'hover:bg-surface-tertiary'}`}
              >
                {seg}
              </button>
            </span>
          ))}
        </div>

        <div className="py-4 min-h-[150px]">
          {(() => {
            if (loading) return <div className="flex items-center justify-center py-8 text-text-muted"><Loader2 className="w-5 h-5 animate-spin" /></div>
            if (dirs.length === 0) return <p className="text-sm text-text-muted text-center py-4">{t('local.promote.noSubfolders')}</p>
            return <ul className="space-y-1">{dirs.map(d => (
              <li key={d}>
                <button onClick={() => setPath(path ? `${path}/${d}` : d)}
                  className="w-full flex items-center gap-2 px-3 py-2 rounded-lg text-sm text-text-primary hover:bg-surface-tertiary/60 transition-colors">
                  <Folder className="w-4 h-4 text-cyan-400 flex-shrink-0" />
                  <span className="truncate text-left flex-1 min-w-0">{d}</span>
                  <ChevronRight className="w-4 h-4 text-text-muted" />
                </button>
              </li>
            ))}</ul>
          })()}
        </div>

        <div className="-mx-4 -mb-4 mt-2 border-t border-default p-4 flex flex-col gap-3 bg-surface/40">
          <label className="flex items-center gap-2 text-sm text-text-primary">
            <Plus className="w-4 h-4 text-text-muted flex-shrink-0" />
            <input
              type="text"
              value={newFolder}
              onChange={e => setNewFolder(e.target.value)}
              placeholder={t('local.newSubfolder')}
              className="flex-1 bg-surface-tertiary border border-strong rounded px-3 py-1.5 text-sm focus:outline-none focus:border-cyan-500 text-text-primary"
            />
          </label>

          <label className="flex items-center gap-2 text-sm text-text-primary cursor-pointer font-medium transition-colors">
            <input
              type="checkbox"
              checked={renameIA}
              onChange={e => setRenameIA(e.target.checked)}
              className="accent-cyan-500 w-4 h-4 rounded border-strong focus:ring-cyan-500 bg-surface-tertiary"
            />
            <span className="flex items-center gap-1.5 text-cyan-700 dark:text-cyan-300 font-semibold bg-cyan-500/15 dark:bg-cyan-950/40 border border-cyan-500/30 dark:border-cyan-800/50 px-2 py-0.5 rounded-full text-xs">
              <Sparkles className="w-3.5 h-3.5 text-cyan-400" />
              {t('local.renameOrganizeAI')}
            </span>
          </label>

          {renameIA && (
            <div className="mt-1 border border-cyan-500/30 dark:border-cyan-800/40 bg-surface-elevated/60 rounded-xl p-3 max-h-48 overflow-y-auto space-y-2 backdrop-blur-md">
              <h3 className="text-xs font-semibold text-cyan-400 flex items-center gap-1">
                <Sparkles className="w-3 h-3" />
                {count > 1 ? t('local.promote.previewTitleCount', { count }) : t('local.promote.previewTitle')}
              </h3>
{(() => {
                if (previewLoading) return <div className="flex items-center gap-2 text-xs text-text-muted py-2 justify-center"><Loader2 className="w-3.5 h-3.5 animate-spin text-cyan-400" /><span>{t('local.promote.analyzing')}</span></div>
                if (previews.length === 0) return <p className="text-xs text-text-muted text-center py-2">{t('local.promote.noPreview')}</p>
                return <div className="space-y-2 divide-y divide-default">{previews.map((p, index) => (
                  <div key={`${p.originalName}-${index}`} className="pt-2 first:pt-0 text-xs space-y-1">
                    <div className="text-[10px] text-text-secondary font-mono truncate" title={p.originalName}>{t('local.promote.fromName', { name: p.originalName })}</div>
                    {p.error ? (
                      <div className="text-red-700 dark:text-red-400 text-[11px] bg-red-500/10 dark:bg-red-950/30 px-2 py-1 rounded border border-red-500/30 dark:border-red-900/30">{t('local.promote.previewRowError', { error: p.error })}</div>
                    ) : (
                      <div className="flex items-start gap-1.5 bg-emerald-500/10 dark:bg-emerald-950/10 border border-emerald-500/30 dark:border-emerald-900/30 px-2 py-1.5 rounded-lg text-emerald-700 dark:text-emerald-300">
                        <ArrowRight className="w-3 h-3 mt-0.5 text-emerald-400 flex-shrink-0" />
                        <div className="font-mono text-[11px] break-all leading-tight">
                          <span className="text-text-muted">{t('local.promote.toLabel')}</span>
                          <span className="font-semibold text-emerald-700 dark:text-emerald-400">{p.targetPath.split('/').slice(0, -1).join('/')}/</span>
                          <span className="text-text-primary font-bold">{p.targetPath.split('/').pop()}</span>
                          <span className="ml-1 px-1.5 py-0.2 text-[9px] font-bold rounded bg-cyan-500/15 dark:bg-cyan-900/40 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30 dark:border-cyan-700/40">{p.kind === 'tv' ? t('local.promote.kindTv') : t('local.promote.kindMovie')}</span>
                        </div>
                      </div>
                    )}
                  </div>
                ))}</div>
              })()}
            </div>
          )}

          <div className="text-xs text-text-muted flex items-start gap-1.5">
            <FolderOpen className="w-3.5 h-3.5 mt-0.5 flex-shrink-0" />
            <span>
              <Trans i18nKey="local.destinationLabel" values={{ dest: `${destLabel}/${finalTarget || ''}` }} components={{ mono: <span className="text-text-primary font-mono" /> }} />
              {!finalTarget && <span className="text-text-muted">{t('local.rootSuffix')}</span>}
            </span>
          </div>

          {error && (
            <p className="text-xs text-red-400 bg-red-500/10 border border-red-500/20 rounded px-2 py-1.5">{error}</p>
          )}
        </div>
      </>
    </Sheet>
  )
}
