/** The ids from one row to another, in the order shown, both included. Without
 * a visible start there is only the end. */
export function rangeBetween(ids: readonly string[], from: string | undefined, to: string): string[] {
  const a = from === undefined ? -1 : ids.indexOf(from), b = ids.indexOf(to)
  if (a < 0 || b < 0) return [to]
  return ids.slice(Math.min(a, b), Math.max(a, b) + 1)
}

export function toggled(selected: ReadonlySet<string>, id: string): Set<string> {
  const next = new Set(selected)
  if (!next.delete(id)) next.add(id)
  return next
}

export function inverted(ids: readonly string[], selected: ReadonlySet<string>): Set<string> {
  return new Set(ids.filter(id => !selected.has(id)))
}
