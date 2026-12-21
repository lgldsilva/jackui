import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { isCancel } from 'axios'
import { useVisiblePolling } from '../../lib/useVisiblePolling'
import { Loader2, ArrowDown, ArrowUp, Users } from 'lucide-react'
import { PeerInfo, downloadPeers } from '../../api/downloads'
import { useAuthOptional } from '../../auth/AuthContext'
import { formatRate, formatBytesOrDash } from '../../lib/format'

type Props = { readonly downloadId: number }

// Sorts the most "interesting" peers to the top: who we're sending to first
// (matters for ratio), then who sends to us, then highest availability.
function sortPeers(peers: PeerInfo[]): PeerInfo[] {
  return [...peers].sort((a, b) =>
    b.upRate - a.upRate || b.downRate - a.downRate || b.availability - b.availability,
  )
}

type Direction = 'receiving' | 'sending' | 'both' | 'idle'

// Row identity: connId (unique per connection — reconnects and parallel
// TCP/uTP connections split) with a best-effort fallback for responses
// without one.
function peerKey(p: PeerInfo): string {
  return p.connId ?? `${p.addr}|${p.network ?? ''}`
}

type PeerTotals = { down: number; up: number; at: number }

// Direction is derived ONLY here: total-byte deltas over the elapsed interval
// between polls, per connection. Any bytes moved in the window mark that
// direction active; nothing moved → idle. Lifetime totals and instantaneous
// "last write" rates both misreport idle connections, and a connection with
// no previous sample (first frame / new row) stays idle until the next poll
// proves otherwise.
function directionFromDelta(prev: PeerTotals | undefined, p: PeerInfo, now: number): Direction {
  if (!prev) return 'idle'
  const elapsed = now - prev.at
  if (elapsed <= 0) return 'idle'
  const down = Math.max(0, p.downloaded - prev.down)
  const up = Math.max(0, p.uploaded - prev.up)
  if (down > 0 && up > 0) return 'both'
  if (down > 0) return 'receiving'
  if (up > 0) return 'sending'
  return 'idle'
}

// Full ip:port for the interactive-admin response; IPv6 needs brackets.
function fullAddress(ip: string, port: number): string {
  return ip.includes(':') ? `[${ip}]:${port}` : `${ip}:${port}`
}

// An aborted load (selection/auth change or unmount) is not an error: axios
// rejects with CanceledError, but a raw AbortError (e.g. from a mocked or
// detached signal) must stay silent too.
function isAbort(e: unknown): boolean {
  return isCancel(e) || (e as Error)?.name === 'AbortError' || (e as { code?: string })?.code === 'ERR_CANCELED'
}

// The auth identity this view's data belongs to. Changing user (or auth
// flipping on/off) must reset the peer list: rows fetched under one identity
// must never render under another. useAuthOptional returns null outside
// <AuthProvider> (bare/test contexts) — the identity then simply stays fixed,
// and hook order is unaffected.
function useAuthKey(): string {
  const auth = useAuthOptional()
  if (!auth) return 'no-provider'
  return `${auth.enabled ? 'on' : 'off'}:${auth.user?.id ?? 'anon'}:${auth.user?.role ?? ''}`
}

// PeersTab lists the torrent's connected peers, polling every 2s while
// mounted (the parent only mounts it when the tab is open). The full ip:port
// is shown ONLY when the response carries one (interactive admin); everyone
// else sees the masked prefix, keyed apart by connId. Direction comes from
// total-byte deltas between polls (see directionFromDelta); encryption is
// never claimed — the backend exposes no negotiated encryption state.
//
// Peer state is REMOUNTED via the authKey+downloadId key: a selection or auth
// change tears the old instance down (aborting its pending response and
// discarding late answers via the generation guard) so no stale first frame
// ever renders under the new identity.
export default function PeersTab({ downloadId }: Props) {
  const authKey = useAuthKey()
  return <PeersTabBody key={`${authKey}:${downloadId}`} downloadId={downloadId} />
}

function PeersTabBody({ downloadId }: Props) {
  const { t } = useTranslation()
  const [peers, setPeers] = useState<PeerInfo[]>([])
  const [directions, setDirections] = useState<Map<string, Direction>>(new Map())
  const [active, setActive] = useState(true)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const abortRef = useRef<AbortController | null>(null)
  const generationRef = useRef(0)
  const totalsRef = useRef(new Map<string, PeerTotals>())
  const inFlightRef = useRef(false)

  const load = useCallback(async () => {
    // One request at a time: the first manual load and the visible-poll loop
    // otherwise overlap at the 2s boundary. A skipped tick simply re-arms.
    if (inFlightRef.current) return
    const controller = abortRef.current
    if (!controller) return
    inFlightRef.current = true
    const generation = generationRef.current
    try {
      const d = await downloadPeers(downloadId, controller.signal)
      // A selection/auth change remounted the view: this response is stale.
      if (generation !== generationRef.current) return
      const now = Date.now()
      const prev = totalsRef.current
      const next = new Map<string, PeerTotals>()
      const dirs = new Map<string, Direction>()
      for (const p of d.peers) {
        const key = peerKey(p)
        dirs.set(key, directionFromDelta(prev.get(key), p, now))
        next.set(key, { down: p.downloaded, up: p.uploaded, at: now })
      }
      totalsRef.current = next
      setDirections(dirs)
      setPeers(d.peers)
      setActive(d.active)
      setError('')
    } catch (e: unknown) {
      // Aborted loads (selection/auth change or unmount) are not errors.
      if (generation !== generationRef.current || isAbort(e)) return
      setError((e as Error)?.message || t('downloads.inspect.peers.errorLoading'))
    } finally {
      // Only THIS load may release the guard: a stale (disposed) load resolving
      // after a newer request started must not clear the newer one's flag. The
      // unmount/strict-mode cleanup already released it when the generation
      // moved.
      if (generation === generationRef.current) {
        inFlightRef.current = false
        setLoading(false)
      }
    }
  }, [downloadId, t])

  useEffect(() => {
    const controller = new AbortController()
    abortRef.current = controller
    generationRef.current += 1
    void load()
    // Cleanup also invalidates THIS instance's in-flight responses: a late
    // answer (e.g. an admin payload landing after the identity changed) is
    // discarded by the generation check, not merely aborted.
    return () => {
      generationRef.current += 1
      // Release the in-flight guard here too: under StrictMode the effect
      // remounts on the SAME instance (refs kept), so the re-run's load would
      // otherwise be skipped forever by a flag held by the aborted first load.
      inFlightRef.current = false
      controller.abort()
    }
  }, [load])

  useVisiblePolling(load, 2000)

  if (loading && peers.length === 0) {
    return (
      <div className="flex items-center gap-2 text-text-secondary py-8 justify-center">
        <Loader2 className="w-4 h-4 animate-spin" />
        {t('downloads.inspect.peers.loading')}
      </div>
    )
  }
  if (error) {
    return <p className="text-sm text-red-400 py-6 text-center">{error}</p>
  }
  if (!active) {
    return (
      <p className="text-sm text-text-muted py-6 text-center">
        {t('downloads.inspect.peers.inactive')}
      </p>
    )
  }
  if (peers.length === 0) {
    return (
      <div className="flex flex-col items-center gap-2 text-text-muted py-8">
        <Users className="w-6 h-6 opacity-50" />
        <p className="text-sm">{t('downloads.inspect.peers.noPeers')}</p>
      </div>
    )
  }

  const sorted = sortPeers(peers)
  const sending = sorted.filter((p) => {
    const d = directions.get(peerKey(p))
    return d === 'sending' || d === 'both'
  }).length
  const seeders = sorted.filter((p) => p.isSeeder).length

  return (
    <div className="space-y-3">
      <div className="flex items-center gap-3 text-xs text-text-muted">
        <span>{t('downloads.inspect.peers.peersCount', { count: peers.length })}</span>
        <span className="text-emerald-600 dark:text-emerald-400">{t('downloads.inspect.peers.summarySending', { count: sending })}</span>
        <span>{t('downloads.inspect.peers.seedersCount', { count: seeders })}</span>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full text-xs">
          <thead>
            <tr className="text-left text-text-muted border-b border-default">
              <th className="py-1.5 pr-2 font-medium">{t('downloads.inspect.peers.headerPeer')}</th>
              <th className="py-1.5 px-2 font-medium">{t('downloads.inspect.peers.headerAvailable')}</th>
              <th className="py-1.5 px-2 font-medium text-right whitespace-nowrap"><ArrowDown className="w-3 h-3 inline" /></th>
              <th className="py-1.5 px-2 font-medium text-right whitespace-nowrap"><ArrowUp className="w-3 h-3 inline" /></th>
              <th className="py-1.5 px-2 font-medium text-right whitespace-nowrap">{t('downloads.inspect.peers.headerDownloaded')}</th>
              <th className="py-1.5 px-2 font-medium text-right whitespace-nowrap">{t('downloads.inspect.peers.headerUploaded')}</th>
              <th className="py-1.5 pl-2 font-medium">{t('downloads.inspect.peers.headerDirection')}</th>
            </tr>
          </thead>
          <tbody>
            {sorted.map((p, index) => {
              const direction = directions.get(peerKey(p)) ?? 'idle'
              return (
                <tr key={p.connId ?? `${index}-${p.addr}-${p.network ?? ''}`} className="border-b border-default/50">
                  <td className="py-1.5 pr-2 align-top">
                    {/* Full address only when the admin response carries it; otherwise the masked prefix. */}
                    <code className="font-mono text-text-primary break-all">{p.ip && p.port ? fullAddress(p.ip, p.port) : p.addr || '—'}</code>
                    <div className="text-[10px] text-text-muted flex items-center gap-1">
                      {p.client && <span className="truncate max-w-[140px]" title={p.client}>{p.client}</span>}
                      {p.network && <span className="uppercase">{p.network}</span>}
                    </div>
                  </td>
                  <td className="py-1.5 px-2 align-top min-w-[90px]">
                    <div className="flex items-center gap-1.5">
                      <div className="flex-1 h-1.5 rounded bg-surface overflow-hidden min-w-[40px]">
                        <div
                          className={p.isSeeder ? 'h-full bg-emerald-500' : 'h-full bg-cyan-500'}
                          style={{ width: `${Math.round(p.availability * 100)}%` }}
                        />
                      </div>
                      <span className="text-text-secondary tabular-nums w-9 text-right">{Math.round(p.availability * 100)}%</span>
                    </div>
                  </td>
                  <td className="py-1.5 px-2 text-right align-top tabular-nums whitespace-nowrap text-text-secondary">
                    {p.downRate > 0 ? formatRate(p.downRate) : '—'}
                  </td>
                  <td className="py-1.5 px-2 text-right align-top tabular-nums whitespace-nowrap text-text-secondary">
                    {p.upRate > 0 ? <span className="text-emerald-600 dark:text-emerald-400">{formatRate(p.upRate)}</span> : '—'}
                  </td>
                  <td className="py-1.5 px-2 text-right align-top tabular-nums whitespace-nowrap text-text-secondary">
                    {formatBytesOrDash(p.downloaded)}
                  </td>
                  <td className="py-1.5 px-2 text-right align-top tabular-nums whitespace-nowrap text-text-secondary">
                    {formatBytesOrDash(p.uploaded)}
                  </td>
                  <td className="py-1.5 pl-2 align-top">
                    <div className="flex flex-wrap gap-1">
                      <Badge cls={directionBadgeClass(direction)}>
                        {t(`downloads.inspect.peers.direction.${direction}`)}
                      </Badge>
                      {p.isSeeder && <Badge cls="bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30">{t('downloads.inspect.peers.badgeSeeder')}</Badge>}
                    </div>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <p className="text-[10px] text-text-muted">
        {t('downloads.inspect.peers.footerNote')}
      </p>
    </div>
  )
}

function directionBadgeClass(direction: Direction): string {
  switch (direction) {
    case 'receiving': return 'bg-blue-500/15 text-blue-700 dark:text-blue-300 border-blue-500/30'
    case 'sending': return 'bg-cyan-500/15 text-cyan-700 dark:text-cyan-300 border-cyan-500/30'
    case 'both': return 'bg-violet-500/15 text-violet-700 dark:text-violet-300 border-violet-500/30'
    default: return 'bg-surface text-text-muted border-default'
  }
}

function Badge({ children, cls }: { readonly children: React.ReactNode; readonly cls: string }) {
  return <span className={`text-[10px] px-1.5 py-0.5 rounded-md border font-medium whitespace-nowrap ${cls}`}>{children}</span>
}
