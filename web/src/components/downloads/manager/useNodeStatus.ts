import { useCallback, useEffect, useRef, useState } from 'react'
import { getStatus } from '../../../api/client'
import { api } from '../../../api/http'
import { useVisiblePolling } from '../../../lib/useVisiblePolling'

const POLL_MS = 30_000

type Pair = { down: number; up: number }
/** GET /downloads/node-status; null is "unknown", never zero. */
export type NodeStatus = {
  freeBytes: number | null
  dhtNodes: number | null
  port: 'reachable' | 'unreachable' | 'unknown'
  /** Bytes moved since the server started. */
  session: Pair
  /** Caps in force in bytes/s; 0 = unlimited. */
  limits: Pair
}
export type PeerPort = { listen: number; forwarded?: number; vpn: 'aligned' | 'unknown' | 'off' | 'mismatch' }
export type NodeState = {
  node?: NodeStatus
  peer?: PeerPort
  /** The page's rates and limits are this server's own; on an edge node the
   * status comes from the primary, so its totals would not match them. */
  primary: boolean
}

async function read<T>(path: string) {
  try { return (await api.get<T>(path, { timeout: 6000 })).data } catch { return undefined }
}

async function readRole() {
  try { return (await getStatus()).role } catch { return undefined }
}

/** The node behind the queue, read while the tab is visible and again whenever
 * `view` changes (the limits are edited in another view). */
export function useNodeStatus(admin: boolean, view: string): NodeState {
  const [state, setState] = useState<NodeState>({ primary: false })
  const run = useRef(0)
  const role = useRef<string>()
  const load = useCallback(async () => {
    if (document.hidden) return
    const mine = ++run.current
    const [node, peer] = await Promise.all([
      read<NodeStatus>('/downloads/node-status'),
      admin ? read<PeerPort>('/downloads/peer-port') : undefined,
      (async () => { role.current ??= await readRole() })(),
    ])
    if (mine !== run.current) return
    setState({ node: node?.session && node.limits ? node : undefined, peer, primary: role.current === 'primary' })
  }, [admin])
  useEffect(() => {
    void load()
    return () => { run.current++ }
  }, [load, view])
  useVisiblePolling(load, POLL_MS)
  return state
}
