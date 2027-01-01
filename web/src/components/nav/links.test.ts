import { describe, expect, it } from 'vitest'
import { activeLink, NAV_GROUPS } from './links'

describe('menu entries', () => {
  it('lists every screen once', () => {
    const all = NAV_GROUPS.flatMap(group => group.links.map(link => link.to))
    expect(new Set(all).size).toBe(all.length)
    expect([...all].sort()).toEqual([
      '/', '/chat', '/discover', '/downloads', '/favorites', '/history', '/library', '/local',
      '/playlists', '/search', '/settings', '/stats', '/watchlist',
    ])
  })

  it.each([
    ['/', '/'], ['/library', '/library'], ['/playlists/42', '/playlists'], ['/series/7', '/discover'], ['/Settings', '/settings'], ['/library/', '/library'],
  ])('marks %s as %s', (path, link) => { expect(activeLink(path)).toBe(link) })

  it.each(['/login', '/link', '/incoming', '/nothing', '/librarything', '/library/nothing', '/playlists/1/2', '/series'])('has no menu on %s', path => {
    expect(activeLink(path)).toBeUndefined()
  })
})
