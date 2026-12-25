import { describe, expect, it } from 'vitest'
import i18n from './i18n'
import { EMPTY_FILE, packSeedProblem, pubSeedProblem, seedReasonText } from './seedReason'
import { seedStatus } from './drivePublications'

const incomplete = 'waiting for every file of the pack to be verified before seeding from Drive'

describe('seedReasonText', () => {
  it('translates a known reason and keeps an unknown one', async () => {
    await i18n.changeLanguage('pt-BR')
    expect(seedReasonText(i18n.t, incomplete)).toBe('falta verificar algum arquivo do pacote no Drive')
    expect(seedReasonText(i18n.t, 'something new')).toBe('something new')
    expect(seedReasonText(i18n.t, 'toString')).toBe('toString')
  })
})

describe('pubSeedProblem', () => {
  const p = { seedRequested: true, seeding: false, seedError: incomplete }
  it('is the reason of a requested seed that does not run', () => {
    expect(pubSeedProblem(p)).toBe(incomplete)
    expect(seedStatus(p)).toBe('blocked')
    // Linked, but its copy is gone.
    expect(seedStatus({ ...p, seeding: true })).toBe('blocked')
  })
  it('is nothing when not asked, healthy, archived or empty', () => {
    expect(pubSeedProblem({ ...p, seedRequested: false })).toBe('')
    expect(pubSeedProblem({ ...p, seedError: undefined })).toBe('')
    expect(pubSeedProblem({ ...p, archivedAt: '2026-12-25T00:00:00Z' })).toBe('')
    expect(pubSeedProblem({ ...p, seedError: EMPTY_FILE })).toBe('')
  })
})

describe('packSeedProblem', () => {
  const p = { total: 10, archived: 0, seedRequested: 10, seeding: 0, seedErrors: 10, seedReason: incomplete }
  it('is the reason of a pack that seeds nothing', () => {
    expect(packSeedProblem(p)).toBe(incomplete)
    expect(packSeedProblem({ ...p, seeding: 10 })).toBe(incomplete)
  })
  it('is nothing while the pack seeds, is archived, not asked or older server', () => {
    expect(packSeedProblem({ ...p, seeding: 10, seedErrors: 1 })).toBe('')
    expect(packSeedProblem({ ...p, archived: 10 })).toBe('')
    expect(packSeedProblem({ ...p, seedRequested: 0 })).toBe('')
    expect(packSeedProblem({ ...p, seedReason: undefined })).toBe('')
  })
})
