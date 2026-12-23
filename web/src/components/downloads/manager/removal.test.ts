import { beforeEach, expect, it } from 'vitest'
import type { RemovalReport } from '../../../api/downloadRemoval'
import i18n from '../../../lib/i18n'
import en from '../../../locales/en.json'
import pt from '../../../locales/pt.json'
import type { Row } from './queue'
import { removalSummary } from './removal'

beforeEach(() => i18n.changeLanguage('en'))
const row = (hash: string) => ({ hash, name: 'Pack ' + hash }) as Row
const report = (torrents: RemovalReport['torrents'], extra: Partial<RemovalReport> = {}): RemovalReport =>
  ({ done: true, deleted: 1, total: 1, skipped: [], torrents, ...extra })
const say = (r: RemovalReport, rows: Row[], refused = 0) => removalSummary(r, rows, refused, i18n.t)

it('counts what went and says why the rest stayed', () => {
  const r = report([{ infoHash: 'a', deletedFiles: 3, kept: [{ reason: 'in_use', files: 2 }, { reason: 'moving', files: 1 }] }])
  expect(say(r, [row('A')])).toBe('3 files deleted · 2 files kept: another download uses them · 1 file kept: they are being moved')
})

it('never claims a deletion that did not happen', () => {
  expect(say(report([{ infoHash: 'a', deletedFiles: 0, kept: [{ reason: 'archived', files: 0 }] }]), [row('a')]))
    .toBe('No files deleted · Files kept: the download was archived')
  expect(say(report([{ infoHash: 'a', deletedFiles: 0, kept: [] }]), [row('a')])).toBe('No files deleted: none were found on disk')
  expect(say(report([{ infoHash: 'a', deletedFiles: 1, kept: [{ reason: 'from_the_future', files: 1 }] }]), [row('a')]))
    .toBe('1 file deleted · 1 file kept: for a reason this page does not know')
})

it('names the torrents of a bulk removal, up to three', () => {
  const kept = [{ reason: 'active', files: 1 }]
  const all = ['a', 'b', 'c', 'd', 'e', 'f']
  const r = report([{ infoHash: 'z', deletedFiles: 4, kept: [] }, ...all.slice(0, 5).map(infoHash => ({ infoHash, deletedFiles: 0, kept })), { infoHash: 'x', deletedFiles: 0, kept }])
  expect(say(r, [...all, 'z'].map(row))).toBe('4 files deleted'
    + ' · Pack a: 1 file kept: the torrent is still active or being played'
    + ' · Pack b: 1 file kept: the torrent is still active or being played'
    + ' · Pack c: 1 file kept: the torrent is still active or being played'
    + ' · Files kept in 3 more torrents')
})

it('tells the rows that did not leave the list', () => {
  const r = report([], { deleted: 0, skipped: [2, 3] })
  expect(say(r, [row('a')], 1)).toBe('No files deleted · 2 items skipped: already gone or not yours · Failed to remove 1 item(s).')
})

it('has every reason of the server in both languages', () => {
  const codes = ['archived', 'linked', 'drive_copy', 'not_placed', 'no_metainfo', 'outside_roots', 'symlink', 'other_file', 'promoted', 'active', 'in_use', 'publishing', 'moving', 'unknown_use', 'offline', 'read_only', 'failed', 'content_differs', 'unverified', 'unresolved', 'drive_unknown', 'interrupted', 'favorite']
  for (const { manager } of [pt, en]) expect(Object.keys(manager.remove.reason).sort()).toEqual([...codes, 'other'].sort())
})
