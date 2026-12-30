import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import i18n from 'i18next'
import type { SeriesCatalog } from '../api/tmdb'
import type { Owned } from '../lib/seriesOwned'
import type { SeriesChoice, SeriesPlan, SeriesSource } from '../lib/seriesSources'
import SeriesPreview from './SeriesPreview'

// The destination picker lists the server's folders; this is about the episodes.
vi.mock('./DownloadDestinationPicker', () => ({ default: () => null }))

const hashOf = (tag: string) => tag.padEnd(40, '0')
// One episode and its file in each release: 100 B in the pack "a", 30 B in a single.
function filmed(season: number, number: number, ...releases: readonly [tag: string, index: number][]): SeriesChoice {
  return { episode: { season, episode: number, name: `Ep ${number}`, airDate: '' }, sources: releases.map(([tag, index]) => ({
    info: { infoHash: hashOf(tag) }, result: { title: tag }, source: 'magnet:?xt=urn:btih:' + hashOf(tag),
    file: { index, size: tag === 'a' ? 100 : 30, path: `${tag}-${index}.mkv` } } as SeriesSource)) }
}
const catalog = { id: 7, title: 'Blue', originalTitle: 'Blue', year: 2024, episodes: [] } as unknown as SeriesCatalog
// Eleven episodes: E01 is on the pack, E02–E09 on singles the pack also holds, E10 on a single
// it does not, and E11 is already on Drive.
const choices = [filmed(1, 1, ['a', 1]), ...Array.from({ length: 8 }, (_, i) => filmed(1, i + 2, [`s${i + 2}`, 1], ['a', i + 2])), filmed(1, 10, ['s10', 1]), filmed(1, 11, ['a', 11])]
const owned: Owned = { files: [{ infoHash: hashOf('a'), fileIndex: 11 }], dropped: [] }
const nothing: Owned = { files: [], dropped: [] }
const ui = (plan: SeriesPlan, files: Owned = owned) => <SeriesPreview plan={plan} catalog={catalog} owned={files} close={vi.fn()} />
const title = (season: number, n: number) => `S0${season}E${String(n).padStart(2, '0')} · Ep ${n}`
const row = (season: number, n: number) => screen.getByRole('checkbox', { name: title(season, n) }).closest('li') as HTMLElement
const source = (season: number, n: number) => within(row(season, n)).getByRole('combobox') as HTMLSelectElement
const applyText = (count: number) => i18n.t('seriesDownload.apply', { count })
// Named after the episode too, so that rows sharing a release read apart.
const apply = (season: number, n: number, count: number) => within(row(season, n)).getByRole('button', { name: (accessible: string) => accessible.startsWith(applyText(count)) })
const undo = () => screen.queryByRole('button', { name: i18n.t('seriesDownload.undo') })
const estimate = (size: string) => screen.getByText(i18n.t('seriesDownload.estimate', { size }))

afterEach(cleanup)

it('offers the release of an episode to the compatible episodes of its season, applies it and undoes it', () => {
  render(ui({ choices, failedMetadata: 0, failedSearches: 0 }))
  expect(apply(1, 1, 8)).toBeInTheDocument()
  expect(screen.getByText(i18n.t('seriesDownload.applyHint'))).toBeInTheDocument()
  expect(row(1, 1)).toHaveTextContent(i18n.t('seriesDownload.applyKeeps', { count: 1 }))
  // A single and an owned episode have nothing to spread, and nothing else changed.
  expect(within(row(1, 2)).queryByRole('button')).toBeNull()
  expect(within(row(1, 10)).queryByRole('button')).toBeNull()
  expect(screen.getByRole('checkbox', { name: title(1, 11) })).toBeDisabled()
  expect(undo()).toBeNull()
  expect(estimate('370 B')).toBeInTheDocument()

  fireEvent.click(apply(1, 1, 8))
  for (let n = 2; n <= 9; n++) expect(source(1, n).value).toBe('1')
  expect([source(1, 1).value, source(1, 10).value]).toEqual(['0', '0'])
  expect(screen.getByRole('checkbox', { name: title(1, 11) })).toBeDisabled()
  // Nothing left to apply from E01, and the estimate follows the new selection.
  expect(within(row(1, 1)).queryByRole('button')).toBeNull()
  expect(estimate('930 B')).toBeInTheDocument()
  expect(screen.getByText(i18n.t('seriesDownload.applied', { count: 8 }))).toBeInTheDocument()

  fireEvent.click(undo()!)
  for (let n = 2; n <= 9; n++) expect(source(1, n).value).toBe('0')
  expect(estimate('370 B')).toBeInTheDocument()
  expect(undo()).toBeNull()
  expect(apply(1, 1, 8)).toBeInTheDocument()
})

it('keeps keyboard focus: the header undo takes it on apply, the episode\'s button takes it back on undo', () => {
  render(ui({ choices, failedMetadata: 0, failedSearches: 0 }))
  apply(1, 1, 8).focus()
  fireEvent.click(apply(1, 1, 8))
  expect(undo()).toHaveFocus()
  fireEvent.click(undo()!)
  expect(apply(1, 1, 8)).toHaveFocus()
})

it.each([
  ['clear all', () => i18n.t('seriesDownload.none')],
  ['select all', () => i18n.t('seriesDownload.select')],
  ['toggle the season', () => i18n.t('seriesDownload.toggleSeason', { season: 1 })],
])('hides the undo once the selection is edited by %s', (_, name) => {
  render(ui({ choices, failedMetadata: 0, failedSearches: 0 }))
  fireEvent.click(apply(1, 1, 8))
  expect(undo()).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: name() }))
  expect(undo()).toBeNull()
})

it('hides the undo once the selection is edited another way', () => {
  render(ui({ choices, failedMetadata: 0, failedSearches: 0 }))
  fireEvent.click(apply(1, 1, 8))
  expect(undo()).toBeInTheDocument()
  fireEvent.change(source(1, 3), { target: { value: '0' } })
  expect(undo()).toBeNull()
  // Only that episode went back; undo would have reverted the edit too.
  expect([source(1, 3).value, source(1, 4).value]).toEqual(['0', '1'])
})

it('spreads within the season of the episode, whether one season or all were searched', () => {
  const both: SeriesChoice[] = [filmed(1, 1, ['a', 1]), filmed(1, 2, ['s2', 1], ['a', 2]), filmed(2, 1, ['a', 3]), filmed(2, 2, ['s4', 1], ['a', 4])]
  render(ui({ choices: both, failedMetadata: 0, failedSearches: 0 }, nothing))
  fireEvent.click(apply(1, 1, 1))
  expect([source(1, 2).value, source(2, 2).value]).toEqual(['1', '0'])
  expect(apply(2, 1, 1)).toBeInTheDocument()
})

it('shows nothing new when no two episodes share a release', () => {
  render(ui({ choices: [filmed(1, 1, ['x', 1]), filmed(1, 2, ['y', 1])], failedMetadata: 0, failedSearches: 0 }, nothing))
  expect(document.querySelectorAll('li button')).toHaveLength(0)
  expect(screen.queryByText(i18n.t('seriesDownload.applyHint'))).toBeNull()
  expect(undo()).toBeNull()
})
