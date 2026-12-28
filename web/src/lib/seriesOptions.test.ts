import { expect, it } from 'vitest'
import { seriesFolder } from './seriesOptions'

it.each([
  [{ id: 7, title: 'Blue', year: 2024 }, [1, 1], 'Blue (2024)/Season 01'],
  [{ id: 7, title: 'Blue' }, [12], 'Blue/Season 12'],
  [{ id: 7, title: 'Blue', year: 2024 }, [1, 2], 'Blue (2024)'],
  [{ id: 7, title: 'Blue' }, [], 'Blue'],
  [{ id: 7, title: '../../etc/passwd' }, [1], '-..-etc-passwd/Season 01'],
  [{ id: 7, title: ' ..\u0000 ' }, [1], 'TMDB 7/Season 01'],
  [{ id: 7, title: 'AC/DC\\Live ' }, [1], 'AC-DC-Live/Season 01'],
])('names the folder of %o', (catalog, seasons, want) => {
  expect(seriesFolder(catalog, seasons)).toBe(want)
})
it('fits a long title in a folder name, year included, without splitting a character', () => {
  const name = seriesFolder({ id: 1, title: '😀'.repeat(300), year: 2024 }, [])
  expect(name).toBe('😀'.repeat(60) + ' (2024)')
  expect(new TextEncoder().encode(name).length).toBeLessThanOrEqual(255)
})
