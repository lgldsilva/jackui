// What the filters of the file list let through. Pure: the menu only edits a
// Filters value, and the tree is built from the rows that pass.
import { detectViewerKind } from '../../../viewer/viewerKind'
import { isAudioPath, isVideoPath } from '../../../../lib/mediaExtensions'
import type { FileRow } from '../files'
import { fileState } from './model'

export const kinds = ['video', 'audio', 'image', 'subtitle', 'document', 'other'] as const
export type Kind = typeof kinds[number]
export const stages = ['done', 'pending', 'failed'] as const
export type Stage = typeof stages[number]
const MB = 1024 * 1024
export const sizes: readonly number[] = [MB, 50 * MB, 500 * MB]

/** No kind means every kind; over is a minimum in bytes. */
export type Filters = { kinds: readonly Kind[]; stage?: Stage; over?: number }
export const noFilters: Filters = { kinds: [] }

const SUBTITLE = /\.(?:srt|vtt|ass|ssa|sub|smi|sup|idx)$/i
const OFFICE = /\.(?:docx?|odt|rtf|xlsx?|ods|pptx?|odp|mobi|azw3?|djvu)$/i
const NOT_DOCUMENTS = new Set(['archive', 'unknown'])

export function kindOf(path: string): Kind {
  if (isVideoPath(path)) return 'video'
  if (isAudioPath(path)) return 'audio'
  if (SUBTITLE.test(path)) return 'subtitle' // before the viewer, which calls it text
  const viewer = detectViewerKind(path)
  if (viewer === 'image') return 'image'
  return OFFICE.test(path) || !NOT_DOCUMENTS.has(viewer) ? 'document' : 'other'
}

function stageOf(row: FileRow): Stage {
  const state = fileState(row)
  if (state === 'failed') return 'failed'
  return state === 'completed' || row.progress >= 100 ? 'done' : 'pending'
}

export const isFiltering = (f: Filters) => f.kinds.length > 0 || !!f.stage || !!f.over

/** Positions of the rows that pass; undefined when nothing is filtered. */
export function passing(rows: readonly FileRow[], kindsOfRows: readonly Kind[], f: Filters): number[] | undefined {
  if (!isFiltering(f)) return undefined
  const out: number[] = []
  rows.forEach((r, i) => {
    if (f.kinds.length && !f.kinds.includes(kindsOfRows[i])) return
    if (f.stage && stageOf(r) !== f.stage) return
    if (!f.over || r.size >= f.over) out.push(i)
  })
  return out
}

/** Files of each kind, whatever the filters: what a choice would add. */
export function countKinds(kindsOfRows: readonly Kind[]): Record<Kind, number> {
  const out = Object.fromEntries(kinds.map(k => [k, 0])) as Record<Kind, number>
  for (const k of kindsOfRows) out[k]++
  return out
}

export const toggleKind = (f: Filters, kind: Kind): Filters =>
  ({ ...f, kinds: f.kinds.includes(kind) ? f.kinds.filter(k => k !== kind) : [...f.kinds, kind] })
