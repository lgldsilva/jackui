import { useEffect, useState } from 'react'
import { Folder, Loader2, Home, ChevronRight, HardDrive } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { DownloadDestination, downloadDestinations, downloadDestBrowse } from '../api/client'
import type { DestinationRef } from '../lib/publication'
import { driveOptionValue, parseDriveOptionValue } from '../lib/driveDirect'
import { isSeedableDestination } from '../lib/drivePublications'
import { useDriveDestinations } from './publication/useDriveDestinations'
import { usePublicationNodes } from './publication/usePublicationNodes'
import { DriveNodePicker } from './publication/DriveNodePicker'
import { effectiveNode, offerNodeChoice } from '../lib/publicationNodes'

// drive is set when the user picked a Google Drive destination instead of a
// homelab folder (destBase/destSubdir are then empty).
// seed asks the Drive publications to keep seeding from Drive (seedable destinations only).
// node is the node that runs the Drive uploads ('' = automatic).
export type Picked = { destBase: string; destSubdir: string; drive: DestinationRef | null; seed: boolean; node: string }

// DownloadDestinationPicker lets the user choose WHERE a download lands: a
// writable destination (mount / promote dir) plus an optional subfolder browsed
// from the server. Emits { destBase, destSubdir } via onChange. An empty base
// means "use the default download dir" (the server's downloadDir/<user>).
// When Drive publication is on, the same select also lists Google Drive
// destinations (the node uploads the chosen files straight to Drive).
// `id` keeps the label bound to the select when two modals mount the picker.
export default function DownloadDestinationPicker({ onChange, id = 'dl-dest-base', localOnly }: {
  readonly localOnly?: boolean
  readonly onChange: (v: Picked) => void
  readonly id?: string
}) {
  const { t } = useTranslation()
  const [dests, setDests] = useState<DownloadDestination[]>([])
  const [base, setBase] = useState('') // "" = default
  const [path, setPath] = useState('')
  const [dirs, setDirs] = useState<string[]>([])
  const [newFolder, setNewFolder] = useState('')
  const [loading, setLoading] = useState(false)
  const drives = useDriveDestinations()
  const drive = parseDriveOptionValue(base)
  const localBase = drive ? '' : base
  const [seedChecked, setSeedChecked] = useState(false)
  const seedable = isSeedableDestination(drives, drive)
  const seed = seedable && seedChecked
  const nodes = usePublicationNodes(drive !== null)
  const [nodePick, setNodePick] = useState('')
  const showNodes = offerNodeChoice(drive !== null, nodes)
  const node = showNodes ? effectiveNode(nodePick, nodes) : ''

  useEffect(() => {
    downloadDestinations().then(setDests).catch(() => {})
  }, [])

  useEffect(() => {
    if (!localBase) {
      setDirs([])
      return
    }
    setLoading(true)
    downloadDestBrowse(localBase, path)
      .then((r) => setDirs(r.dirs || []))
      .catch(() => setDirs([]))
      .finally(() => setLoading(false))
  }, [localBase, path])

  const trimmed = newFolder.trim()
  let finalSub = path
  if (trimmed) {
    finalSub = path ? `${path}/${trimmed}` : trimmed
  }
  useEffect(() => {
    onChange({ destBase: localBase, destSubdir: localBase ? finalSub : '', drive: parseDriveOptionValue(base), seed, node })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [base, finalSub, seed, node])

  const crumbs = path ? path.split('/') : []

  return (
    <div>
      <label htmlFor={id} className="block text-sm font-medium text-text-primary mb-1.5">
        {t('downloads.dest.label')}
      </label>
      <select
        id={id}
        value={base}
        onChange={(e) => { setBase(e.target.value); setPath(''); setNewFolder(''); setSeedChecked(false) }}
        className="input-field"
      >
        <optgroup label={t('downloads.dest.homelabGroup')}>
          <option value="">{t('downloads.dest.default')}</option>
          {dests.map((d) => (
            <option key={d.path} value={d.path}>{d.name}</option>
          ))}
        </optgroup>
        {!localOnly && drives.length > 0 && (
          <optgroup label={t('downloads.dest.driveGroup')}>
            {drives.map((d) => (
              <option key={driveOptionValue(d)} value={driveOptionValue(d)} title={d.accountId}>
                {t('downloads.dest.driveOption', { name: d.logicalId })}
              </option>
            ))}
          </optgroup>
        )}
      </select>

      {drive && (
        <p className="text-[11px] text-text-muted mt-1.5">{t('downloads.dest.driveHint', { account: drive.accountId })}</p>
      )}
      {seedable && (
        <label className="flex items-center gap-2 text-xs text-text-primary mt-1.5 cursor-pointer">
          <input type="checkbox" checked={seedChecked} onChange={(e) => setSeedChecked(e.target.checked)} className="accent-cyan-500" />
          {t('downloads.dest.driveSeed')}
        </label>
      )}
      {showNodes && <DriveNodePicker id={`${id}-node`} nodes={nodes} value={node} onChange={setNodePick} />}

      {localBase && (
        <div className="mt-2 border border-default rounded-lg bg-surface p-2">
          {/* Breadcrumb */}
          <div className="flex items-center gap-1 text-xs text-text-muted flex-wrap mb-1.5">
            <button type="button" onClick={() => setPath('')} className="flex items-center gap-1 hover:text-text-primary">
              <Home className="w-3.5 h-3.5" />
            </button>
            {crumbs.map((seg, i) => (
              <span key={`${seg}-${i}`} className="flex items-center gap-1">
                <ChevronRight className="w-3 h-3" />
                <button
                  type="button"
                  onClick={() => setPath(crumbs.slice(0, i + 1).join('/'))}
                  className="hover:text-text-primary"
                >
                  {seg}
                </button>
              </span>
            ))}
          </div>

          {/* Subfolder list */}
          {loading ? (
            <div className="flex items-center gap-2 text-xs text-text-muted py-2">
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
              {t('downloads.dest.loading')}
            </div>
          ) : (
            <ul className="max-h-40 overflow-y-auto">
              {dirs.length === 0 && (
                <li className="text-xs text-text-muted px-1 py-1.5 flex items-center gap-1">
                  <HardDrive className="w-3.5 h-3.5" />
                  {t('downloads.dest.empty')}
                </li>
              )}
              {dirs.map((d) => (
                <li key={d}>
                  <button
                    type="button"
                    onClick={() => setPath(path ? `${path}/${d}` : d)}
                    className="w-full flex items-center gap-2 px-1 py-1.5 text-sm text-text-primary hover:bg-surface-secondary rounded truncate"
                  >
                    <Folder className="w-4 h-4 text-amber-400 flex-shrink-0" />
                    <span className="truncate">{d}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}

          {/* New subfolder */}
          <input
            type="text"
            value={newFolder}
            onChange={(e) => setNewFolder(e.target.value)}
            placeholder={t('downloads.dest.newFolder')}
            className="input-field mt-2 text-sm"
          />
          <p className="text-[11px] text-text-muted mt-1.5">
            {t('downloads.dest.target')}: <span className="text-text-secondary">{finalSub || t('downloads.dest.root')}</span>
          </p>
        </div>
      )}
    </div>
  )
}
