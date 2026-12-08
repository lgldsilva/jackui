import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Code, Table, Search } from 'lucide-react'

type Props = {
  readonly content: string
  readonly delimiter?: ',' | '\t'
}

type CsvState = { rows: string[][]; row: string[]; cell: string; inQuotes: boolean }

function pushRow(st: CsvState) {
  st.row.push(st.cell)
  st.rows.push(st.row)
  st.row = []
  st.cell = ''
}

function stepQuoted(st: CsvState, text: string, i: number): number {
  const ch = text[i]
  if (ch === '"' && text[i + 1] === '"') {
    st.cell += '"'
    return i + 1
  }
  if (ch === '"') st.inQuotes = false
  else st.cell += ch
  return i
}

// RFC-4180-compatible CSV/TSV parser (handles quoted fields and escaped quotes).
export function parseDelimited(text: string, delimiter: ',' | '\t' = ','): string[][] {
  const st: CsvState = { rows: [], row: [], cell: '', inQuotes: false }
  for (let i = 0; i < text.length; i++) {
    if (st.inQuotes) {
      i = stepQuoted(st, text, i)
      continue
    }
    const ch = text[i]
    if (ch === '"') {
      st.inQuotes = true
    } else if (ch === delimiter) {
      st.row.push(st.cell)
      st.cell = ''
    } else if (ch === '\r' || ch === '\n') {
      if (ch === '\r' && text[i + 1] === '\n') i++
      pushRow(st)
    } else {
      st.cell += ch
    }
  }
  if (st.cell.length > 0 || st.row.length > 0) pushRow(st)
  return st.rows.filter((r) => r.some((c) => c.trim() !== ''))
}

export default function CsvViewer({ content, delimiter = ',' }: Props) {
  const { t } = useTranslation()
  const [showRaw, setShowRaw] = useState(false)
  const [filter, setFilter] = useState('')
  const [sortCol, setSortCol] = useState<number | null>(null)
  const [sortAsc, setSortAsc] = useState(true)

  const rows = useMemo(() => parseDelimited(content, delimiter), [content, delimiter])
  const headers = rows[0] ?? []
  const bodyRows = useMemo(() => {
    const q = filter.trim().toLowerCase()
    let data = rows.slice(1)
    if (q) data = data.filter((r) => r.some((c) => c.toLowerCase().includes(q)))
    if (sortCol !== null) {
      data = [...data].sort((a, b) => {
        const av = a[sortCol] ?? ''
        const bv = b[sortCol] ?? ''
        const cmp = av.localeCompare(bv, undefined, { numeric: true })
        return sortAsc ? cmp : -cmp
      })
    }
    return data
  }, [rows, filter, sortCol, sortAsc])

  const toggleSort = (col: number) => {
    if (sortCol === col) setSortAsc((a) => !a)
    else { setSortCol(col); setSortAsc(true) }
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 border-b border-default bg-surface-secondary/60 text-xs flex-shrink-0">
        {!showRaw ? (
          <div className="relative flex-1 max-w-xs">
            <Search className="w-3.5 h-3.5 absolute left-2 top-1/2 -translate-y-1/2 text-text-muted" />
            <input
              type="text"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder={t('viewer.filter_rows')}
              className="w-full bg-surface border border-default rounded pl-7 pr-2 py-1 text-xs text-text-primary focus:outline-none focus:border-green-500/50"
            />
          </div>
        ) : <span />}
        <div className="flex items-center gap-2">
          <span className="text-text-muted tabular-nums">{t('viewer.row_count', { count: bodyRows.length })}</span>
          <button
            type="button"
            onClick={() => setShowRaw((r) => !r)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
          >
            {showRaw ? <Table className="w-3.5 h-3.5" /> : <Code className="w-3.5 h-3.5" />}
            {showRaw ? t('viewer.table') : t('viewer.raw')}
          </button>
        </div>
      </div>

      {showRaw ? (
        <pre className="p-4 text-xs font-mono text-text-primary whitespace-pre-wrap overflow-auto flex-1">{content}</pre>
      ) : (
        <div className="overflow-auto flex-1">
          <table className="w-full text-xs text-left border-collapse">
            <thead className="sticky top-0 bg-surface-secondary z-10">
              <tr>
                {headers.map((h, idx) => (
                  <th
                    key={idx}
                    onClick={() => toggleSort(idx)}
                    className="px-3 py-2 font-semibold text-text-primary border-b border-r border-default cursor-pointer hover:bg-surface-tertiary whitespace-nowrap select-none"
                  >
                    {h || `#${idx + 1}`}
                    {sortCol === idx && (sortAsc ? ' ▲' : ' ▼')}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-default">
              {bodyRows.slice(0, 1000).map((r, rIdx) => (
                <tr key={rIdx} className="hover:bg-surface-tertiary/30">
                  {headers.map((_, cIdx) => (
                    <td key={cIdx} className="px-3 py-1.5 border-r border-default/60 text-text-secondary whitespace-pre-wrap break-words max-w-xs">
                      {r[cIdx] ?? ''}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
