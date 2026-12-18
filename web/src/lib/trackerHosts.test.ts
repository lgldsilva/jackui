import { expect, it } from 'vitest'
import { trackerHosts } from './trackerHosts'

it('groups by exact host, merges tiers and magnet, drops private credentials', () => {
  expect(trackerHosts(['https://user:secret@EXAMPLE.org./private/pass', 'udp://example.org:8080/a', 'https://two.example.org/?token=x', 'garbage', 'data:,private'], 'magnet:?tr=udp%3A%2F%2Ft.example%3A80%2Fa')).toEqual(['example.org', 't.example', 'two.example.org'])
  expect(trackerHosts()).toEqual([])
})

it('rejects empty and encoded UDP hosts', () => {
  expect(trackerHosts(['udp:///announce', 'udp://host%20name/announce'])).toEqual([])
})
