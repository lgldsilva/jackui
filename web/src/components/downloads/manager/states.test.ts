import { describe, expect, it } from 'vitest'
import type { DownloadEntry } from '../../../api/client'
import type { Row } from './queue'
import { isActive, isRunning, stateOf, stateRank, states } from './states'

const row = (state: string, displayState?: string, extra: Partial<Row> = {}) => ({
  id: 'x', name: 'x', hash: 'h', state, size: 0, progress: 0, down: undefined, up: undefined,
  files: displayState === undefined ? [] : [{ displayState } as DownloadEntry], ...extra,
}) as Row

describe('stateOf', () => {
  it('takes every state the server sends over the queue status', () => {
    for (const state of Object.keys(states)) expect(stateOf(row('downloading', state))).toBe(state)
  })
  it.each([
    ['failed', 'error'], ['paused', 'stopped'], ['complete', 'completed'], ['completed', 'completed'], ['uploading', 'uploading'],
    ['downloading', 'downloading'], ['moving', 'moving'], ['queued', 'queued'], ['seeding', 'seeding'], ['from-the-future', 'stopped'],
  ])('falls back from the status %s to %s', (status, state) => {
    expect(stateOf(row(status))).toBe(state)
    expect(stateOf(row(status, ''))).toBe(state)
    expect(stateOf(row(status, 'forced'))).toBe(state) // reserved, never sent
  })
  it('shows an archived row as archived whatever the server computed', () => {
    expect(stateOf(row('archived', 'stopped'))).toBe('archived')
  })
  it('ranks problems first and finished torrents last', () => {
    expect(stateRank(row('failed'))).toBe(0)
    expect(stateRank(row('completed'))).toBeGreaterThan(stateRank(row('seeding')))
  })
})

it('is active while it moves data', () => {
  expect(isActive(row('downloading'))).toBe(true)
  expect(isActive(row('downloading', 'stalledDownloading'))).toBe(false)
  expect(isActive(row('downloading', 'stalledDownloading', { up: 5 }))).toBe(true)
  expect(isActive(row('seeding', 'seeding'))).toBe(true)
  expect(isActive(row('seeding'))).toBe(false) // nobody said it is not idle
  expect(isActive(row('seeding', undefined, { up: 5 }))).toBe(true)
  expect(isActive(row('completed', undefined, { pub: { rateBps: 3 } as Row['pub'] }))).toBe(true)
  expect(isActive(row('completed', undefined, { pack: { rateBps: 3 } as Row['pack'] }))).toBe(true)
})

it('runs unless stopped, failed or finished', () => {
  const running = Object.keys(states).filter(s => isRunning(row(s, s)))
  expect(running).toEqual(['checking', 'moving', 'fetchingMetadata', 'queued', 'downloading', 'stalledDownloading', 'uploading', 'seeding', 'stalledUploading'])
})
