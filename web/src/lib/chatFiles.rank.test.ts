import { describe, expect, it } from 'vitest'
import type { SearchResult } from '../api/client'
import { pickChatFiles } from './chatFiles'
import { rankWithChosenIdentity } from './chatPick'
import { sameTitle, type RankIntent } from './chatRank'

const office = { title: 'The Office', aliases: [], year: 2001, kind: 'tv' as const, season: 2, episode: 3, resolution: '' as const, audio: '' as const }
const known = [2001, 2005].map(year => ({ title: 'The Office', year, kind: 'tv' as const }))

// The whole path from a search result to the marked files.
function marked(release: string, names: string[], intent: RankIntent = office, candidates = known, aliases: string[] = []) {
  const raw = [{ title: release, infoHash: 'a'.repeat(40), seeders: 5 } as SearchResult]
  const { serve, uncertain, other } = rankWithChosenIdentity(raw, intent, aliases, candidates)
  const [found] = [...serve, ...uncertain, ...other]
  const files = names.map((name, index) => ({ index, path: name, isVideo: true }))
  return [...pickChatFiles(files, { ...intent, doubtful: !sameTitle(found.rank) }, release).indices]
}

describe('files of a result that is another title', () => {
  const names = ['The.Office.S02E02.mkv', 'The.Office.S02E03.mkv']
  it.each([
    ['another year', 'The Office (US) S02 (2006) 1080p', known],
    ['no catalog', 'The Office (US) S02 1080p', []],
  ])('marks nothing: %s', (_, release, candidates) => {
    expect(marked(release, names, office, candidates)).toEqual([])
    expect(marked(release.replace('S02', 'S02E01-22'), names, { ...office, episode: 0 }, candidates)).toEqual([])
  })
  it('of a request whose kind is unknown', () => {
    expect(marked('The Office (US) S02 1080p', names, { ...office, kind: 'unknown' }, [])).toEqual([])
  })
  it('found only by another name', () => {
    expect(marked('O Escritório (US) S02 1080p', names, office, known, ['O Escritório'])).toEqual([])
  })
})

it('marks the episode inside a season pack of the requested title', () => {
  const severance = { ...office, title: 'Severance', year: 2022 }
  const names = ['Severance.S02E02.mkv', 'Severance.S02E03.mkv']
  expect(marked('Severance S02 1080p', names, severance, [])).toEqual([1])
})
