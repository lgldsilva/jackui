import type { Column } from './columns'

export const MIN_WIDTH = 36
export const MAX_WIDTH = 580
export const clampWidth = (width: number) => Math.max(MIN_WIDTH, Math.min(MAX_WIDTH, Math.round(width)))

/** Width of what a cell holds, also when an ellipsis cuts it. */
function contentWidth(cell: Element): number {
  const cut = [...cell.querySelectorAll('.truncate')].reduce((n, el) => n + Math.max(0, el.scrollWidth - el.clientWidth), 0)
  const range = document.createRange()
  range.selectNodeContents(cell)
  return range.getBoundingClientRect().width + cut
}

/** Widths that show the header and every row of the given columns whole. The
 * bar of the progress column follows the column, so it has nothing to fit. */
export function fitColumns(grid: HTMLElement, ids: readonly Column[]): Partial<Record<Column, number>> {
  const PADDING = 14
  const sizes: Partial<Record<Column, number>> = {}
  for (const id of ids) {
    if (id === 'progress') continue
    const cells = grid.querySelectorAll(`.dm-label.dm-${id} button, .dm-row>.dm-${id}`)
    sizes[id] = clampWidth([...cells].reduce((n, cell) => Math.max(n, contentWidth(cell)), 0) + PADDING)
  }
  return sizes
}
