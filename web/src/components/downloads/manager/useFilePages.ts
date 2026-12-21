import { useCallback, useState } from 'react'

// Shared pagination state for the manager's file lists. Page numbers are
// 1-based; `offset` is what the Drive API needs, while local views slice.
// Wire as: const paging = useFilePages(total, key); <FilePager total={total} {...paging}/>

export const PAGE_SIZES = [25, 50, 100]
export const MIN_PAGER_TOTAL = 25
const INITIAL_SIZE = 50

type Pages = { key: string; page: number; size: number }

export function useFilePages(total: number, resetKey: string) {
  const [state, setState] = useState<Pages>({ key: resetKey, page: 1, size: INITIAL_SIZE })
  const pageCount = Math.max(1, Math.ceil(total / state.size))

  // Parent/filter change resets synchronously during render, so the first
  // paint already carries page 1 — no stale offset reaches the Drive fetch.
  if (state.key !== resetKey) setState({ key: resetKey, page: 1, size: state.size })
  // A shrunken total clamps the STORED page (not just the derived one), so a
  // later growth never walks back to the old out-of-range page.
  else if (state.page > pageCount) setState((s: Pages) => ({ ...s, page: pageCount }))

  const page = Math.min(state.page, pageCount)

  const onPage = useCallback((next: number) => {
    const target = Math.floor(next)
    if (!Number.isFinite(target)) return
    setState((s: Pages) => ({ ...s, page: Math.max(1, target) }))
  }, [])

  const onSize = useCallback((size: number) => {
    setState((s: Pages) => ({ ...s, page: 1, size }))
  }, [])

  return { page, pageSize: state.size, offset: (page - 1) * state.size, onPage, onSize }
}
