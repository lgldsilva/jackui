import { useEffect, useState, type KeyboardEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from 'lucide-react'
import { MIN_PAGER_TOTAL, PAGE_SIZES } from './useFilePages'
import './filePager.css'

// Compact pager shared by the manager's file lists (state hook: useFilePages).
// Hidden only for tiny lists (total <= 25): a single page under a bigger size
// stays visible so the user can switch back. Enter confirms the typed jump;
// blur/Escape only restore the field.

export type FilePagerProps = Readonly<{
  total: number
  page: number
  pageSize: number
  onPage: (page: number) => void
  onSize: (size: number) => void
}>

export function FilePager({ total, page, pageSize, onPage, onSize }: FilePagerProps) {
  const { t } = useTranslation()
  const pageCount = Math.max(1, Math.ceil(total / pageSize))
  const current = Math.min(Math.max(1, page), pageCount)
  const [jump, setJump] = useState(String(current))
  useEffect(() => { setJump(String(current)) }, [current])

  if (total <= MIN_PAGER_TOTAL) return null

  const start = (current - 1) * pageSize + 1
  const end = Math.min(total, current * pageSize)

  const commit = () => {
    const parsed = Number(jump)
    if (Number.isInteger(parsed) && parsed >= 1 && parsed <= pageCount) {
      if (parsed !== current) onPage(parsed)
    } else setJump(String(current))
  }

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') { e.preventDefault(); commit() }
    if (e.key === 'Escape') setJump(String(current))
  }

  const neighbors = [current - 1, current, current + 1].filter(n => n >= 1 && n <= pageCount)

  return (
    <nav className="dm-file-pager" aria-label={t('manager.pagerNav')}>
      <span className="dm-fp-range">{t('manager.pagerRange', { start, end, total })}</span>
      <span className="dm-fp-group">
        <button type="button" className="dm-fp-btn" aria-label={t('manager.pagerFirst')}
          disabled={current === 1} onClick={() => onPage(1)}><ChevronsLeft size={14} aria-hidden="true"/></button>
        <button type="button" className="dm-fp-btn" aria-label={t('manager.pagerPrev')}
          disabled={current === 1} onClick={() => onPage(current - 1)}><ChevronLeft size={14} aria-hidden="true"/></button>
        {neighbors.map(n => n === current
          ? <button type="button" key={n} className="dm-fp-btn dm-fp-num dm-fp-cur" aria-current="page"
          aria-label={t('manager.pagerPage', { page: n })}>{n}</button>
          : <button type="button" key={n} className="dm-fp-btn dm-fp-num" aria-label={t('manager.pagerPage', { page: n })}
            onClick={() => onPage(n)}>{n}</button>)}
        <button type="button" className="dm-fp-btn" aria-label={t('manager.pagerNext')}
          disabled={current === pageCount} onClick={() => onPage(current + 1)}><ChevronRight size={14} aria-hidden="true"/></button>
        <button type="button" className="dm-fp-btn" aria-label={t('manager.pagerLast')}
          disabled={current === pageCount} onClick={() => onPage(pageCount)}><ChevronsRight size={14} aria-hidden="true"/></button>
      </span>
      <span className="dm-fp-end">
        <span className="dm-fp-status">{t('manager.pagerPageOf', { page: current, total: pageCount })}</span>
        <span className="dm-fp-field dm-fp-goto">
          <span className="dm-fp-label">{t('manager.pagerGoToLabel')}</span>
          <input type="number" className="dm-fp-jump" min={1} max={pageCount} value={jump}
            aria-label={t('manager.pagerGoTo')} onChange={e => setJump(e.target.value)}
            onKeyDown={onKeyDown} onBlur={() => setJump(String(current))}/>
        </span>
        <span className="dm-fp-field">
          <span className="dm-fp-label">{t('manager.pagerSizeLabel')}</span>
          <select className="dm-fp-size" aria-label={t('manager.pagerSize')} value={pageSize}
            onChange={e => onSize(Number(e.target.value))}>
            {PAGE_SIZES.map(s => <option key={s} value={s}>{s}</option>)}
          </select>
        </span>
      </span>
    </nav>
  )
}
