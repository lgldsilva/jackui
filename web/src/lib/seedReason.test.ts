import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import i18n from './i18n'
import { EMPTY_FILE, packSeedProblem, pubSeedProblem, seedReasonText } from './seedReason'
import { seedStatus } from './drivePublications'

const missing = 'file not found on the Drive mount'
const incomplete = 'waiting for every file of the pack to be verified before seeding from Drive'

describe('seedReasonText', () => {
  it('translates a known reason and keeps an unknown one', async () => {
    await i18n.changeLanguage('pt-BR')
    expect(seedReasonText(i18n.t, incomplete)).toBe('falta verificar algum arquivo do pacote no Drive')
    expect(seedReasonText(i18n.t, 'something new')).toBe('something new')
    expect(seedReasonText(i18n.t, 'toString')).toBe('toString')
  })

  it('knows every reason the server records', async () => {
    await i18n.changeLanguage('pt-BR')
    const go = readFileSync('../internal/publicationseed/path.go', 'utf8')
    const reasons = [...go.matchAll(/= errors\.New\("([^"]+)"\)/g)].map(m => m[1])
    reasons.push(/trackerBlocked = "([^"]+)"/.exec(readFileSync('../internal/publicationseed/reconciler.go', 'utf8'))![1])
    expect(reasons.length).toBeGreaterThan(15)
    expect(reasons.filter(r => seedReasonText(i18n.t, r) === r)).toEqual([])
  })
})

describe('pubSeedProblem', () => {
  const p = { seedRequested: true, seeding: false, seedError: missing }
  it('is the reason of a requested seed that does not run', () => {
    expect(pubSeedProblem(p)).toBe(missing)
    expect(seedStatus(p)).toBe('blocked')
    // Linked, but its copy is gone.
    expect(seedStatus({ ...p, seeding: true })).toBe('blocked')
  })
  it('is no fault of a ready file that its pack is still uploading', () => {
    const ready = { ...p, seedError: incomplete }
    expect(pubSeedProblem(ready)).toBe('')
    expect(seedStatus(ready)).toBe('waiting')
  })
  it('is nothing when not asked, healthy, archived or empty', () => {
    expect(pubSeedProblem({ ...p, seedRequested: false })).toBe('')
    expect(pubSeedProblem({ ...p, seedError: undefined })).toBe('')
    expect(pubSeedProblem({ ...p, archivedAt: '2026-12-25T00:00:00Z' })).toBe('')
    expect(pubSeedProblem({ ...p, seedError: EMPTY_FILE })).toBe('')
  })
})

describe('packSeedProblem', () => {
  const p = { total: 10, archived: 0, seedRequested: 10, running: 0, waiting: 0, seedReason: incomplete }
  it('is the recorded reason once every file is on Drive', () => {
    expect(packSeedProblem(p)).toBe(incomplete)
  })
  it('is the archived file that parks the pack', () => {
    expect(packSeedProblem({ ...p, archived: 1 })).toMatch(/archived/)
  })
  it('is nothing while the pack uploads, is archived, not asked or healthy', () => {
    expect(packSeedProblem({ ...p, running: 1 })).toBe('')
    expect(packSeedProblem({ ...p, waiting: 1 })).toBe('')
    expect(packSeedProblem({ ...p, archived: 10 })).toBe('')
    expect(packSeedProblem({ ...p, seedRequested: 0 })).toBe('')
    expect(packSeedProblem({ ...p, seedReason: undefined })).toBe('')
  })
})
