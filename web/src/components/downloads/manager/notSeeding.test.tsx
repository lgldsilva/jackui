import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import i18n from '../../../lib/i18n'
import type { PublicationPack } from '../../../api/publication'
import { matchesFilter } from './filters'
import type { Row } from './queue'
import { StateLabel } from './StateLabel'
import { isActive, isRunning, stateOf } from './states'

const reason = 'drive copy unavailable — mount missing?'
const pack = (over: Partial<PublicationPack> = {}) => ({
  total: 3, running: 0, waiting: 0, archived: 0, seedRequested: 3, seeding: 0, seedErrors: 1, seedReason: reason, ...over,
}) as PublicationPack
const row = (over: Partial<Row> = {}): Row => ({
  id: 'pack:1', name: 'Pack', hash: 'a'.repeat(40), state: 'completed', size: 1, progress: 100,
  down: undefined, up: undefined, files: [], nodes: [], pack: pack(), ...over,
})

beforeEach(async () => { await i18n.changeLanguage('pt-BR') })
afterEach(cleanup)

describe('a finished pack that does not seed', () => {
  it('says so in the state column', () => {
    render(<StateLabel row={row()}/>)
    expect(screen.getByText('Não está semeando')).toBeInTheDocument()
  })

  it('has a filter of its own', () => {
    for (const r of [row(), row({ state: 'seeding', pack: pack({ seeding: 3 }) })]) {
      expect(stateOf(r)).toBe('notSeeding')
      expect(matchesFilter(r, 'notSeeding')).toBe(true)
      expect(matchesFilter(r, 'completed')).toBe(false)
      expect(matchesFilter(r, 'seeding')).toBe(false)
      expect(isActive(r)).toBe(false)
      expect(isRunning(r)).toBe(false)
    }
  })

  it('leaves the other states alone', () => {
    expect(stateOf(row({ state: 'uploading' }))).toBe('uploading')
    expect(stateOf(row({ state: 'archived' }))).toBe('archived')
    expect(stateOf(row({ state: 'seeding', pack: pack({ seeding: 3, seedErrors: 0, seedReason: undefined }) }))).toBe('seeding')
    expect(stateOf(row({ pack: pack({ seedRequested: 0 }) }))).toBe('completed')
  })
})
