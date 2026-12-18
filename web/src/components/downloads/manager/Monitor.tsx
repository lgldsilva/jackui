import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { api } from '../../../api/http'
import { speed } from './ManagerTable'

type Status = { listen: number; forwarded?: number; vpn: 'aligned' | 'unknown' | 'off' | 'mismatch' }

export function PortStatus() {
  const { t } = useTranslation()
  const [status, setStatus] = useState<Status>()
  useEffect(() => {
    const ctrl = new AbortController()
    async function poll() {
      if (document.hidden) return
      try {
        const res = await api.get<Status>('/downloads/peer-port', { signal: ctrl.signal, timeout: 6000 })
        if (!ctrl.signal.aborted) setStatus(res.data)
      } catch { if (!ctrl.signal.aborted) setStatus(undefined) }
    }
    void poll()
    const id = setInterval(poll, 60000)
    return () => { ctrl.abort(); clearInterval(id) }
  }, [])
  return <span title={t('manager.external')} className={status?.vpn === 'mismatch' ? 'dm-risk' : ''}>
    {t('manager.port')} {status?.listen || '—'} · {t(`manager.${status?.vpn ?? 'unknown'}`)} {status?.forwarded}
  </span>
}

export function Monitor({ down, up, sample }: Readonly<{down:number; up:number; sample: unknown}>) {
  const [history, setHistory] = useState<number[][]>([])
  useEffect(() => { setHistory(prev => [...prev.slice(-39), [down,up]]) }, [sample,down,up])
  return <div className="dm-rates">
    {[down, up].map((v,i) => {
      const peak = Math.max(1, ...history.map(s => s[i]))
      const points = history.map((s, n) => {
        const x = n * 78 / Math.max(1, history.length - 1)
        const y = 22 - (s[i] * 20 / peak)
        return `${x},${y}`
      }).join(' ')
      return <span className={i ? 'dm-up' : 'dm-down'} key={i ? 'up' : 'down'}>
        {i ? <ArrowUp size={16}/> : <ArrowDown size={16}/>}{speed(v)}
        <svg width="80" height="24" aria-hidden="true"><polyline points={points} fill="none" stroke="currentColor" strokeWidth="2"/></svg>
      </span>
    })}
  </div>
}
