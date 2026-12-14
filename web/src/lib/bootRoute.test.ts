import { describe, it, expect } from 'vitest'
import { bootRouteTarget, bootRouteRestore } from './bootRoute'

it('never restores an auth flow, an external URL, or unrecognized parameters', () => {
  for (const route of ['/reset-password?token=example', '/link?code=abc', '/auth/google/callback?code=abc', '//domain', '/unknown']) {
    expect(bootRouteTarget('/', '', route)).toBeNull()
  }
  expect(bootRouteTarget('/', '', '/local?mount=Music&path=live&token=gone')).toBe('/local?mount=Music&path=live')
})

it('leaves a normal browser URL alone and purges unsafe saved routes', () => {
  const key = 'jackui:lastRoute'
  localStorage.setItem(key, JSON.stringify('/library'))
  bootRouteRestore()
  expect(location.pathname).toBe('/')
  localStorage.setItem(key, JSON.stringify('/verify-email?token=fake'))
  bootRouteRestore()
  expect(localStorage.getItem(key)).toBeNull()
})

describe('bootRouteTarget', () => {
  it('restores the saved route when on "/" without a player', () => {
    expect(bootRouteTarget('/', '', '/downloads?tab=paused')).toBe('/downloads?tab=paused')
  })
  it('does nothing outside "/" (a direct deep-link takes care of itself)', () => {
    expect(bootRouteTarget('/library', '', '/downloads')).toBeNull()
  })
  it('nunca sequestra um player deep-link (?play=)', () => {
    expect(bootRouteTarget('/', '?play=HASH&f=2', '/downloads')).toBeNull()
  })
  it('ignora rota salva vazia, raiz ou de login', () => {
    expect(bootRouteTarget('/', '', '')).toBeNull()
    expect(bootRouteTarget('/', '', '/')).toBeNull()
    expect(bootRouteTarget('/', '', '/login')).toBeNull()
  })
})
