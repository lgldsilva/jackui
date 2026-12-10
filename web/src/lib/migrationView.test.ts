import { describe, expect, it } from 'vitest'
import { anyRunning, primaryAction, progressPercent } from './migrationView'
import type { MigrationStatus } from '../api/encMigration'

const base: MigrationStatus = { mount: 'M', state: 'running', filesTotal: 0, filesDone: 0, bytesTotal: 0, bytesDone: 0 }

describe('migrationView', () => {
  it('offers one action per state', () => {
    expect(primaryAction('idle')).toBe('start')
    expect(primaryAction('running')).toBe('pause')
    expect(primaryAction('paused')).toBe('resume')
    expect(primaryAction('failed')).toBe('resume')
    expect(primaryAction('completed')).toBe('restart')
    expect(primaryAction('bogus' as never)).toBeNull()
  })

  it('computes progress from bytes, then files, clamped', () => {
    expect(progressPercent({ ...base, bytesDone: 50, bytesTotal: 200 })).toBe(25)
    expect(progressPercent({ ...base, filesDone: 1, filesTotal: 3 })).toBe(33)
    expect(progressPercent({ ...base })).toBe(0)
    expect(progressPercent({ ...base, bytesDone: 900, bytesTotal: 100 })).toBe(100)
    expect(progressPercent({ ...base, bytesDone: -5, bytesTotal: 100 })).toBe(0)
    expect(progressPercent({ ...base, state: 'completed' })).toBe(100)
  })

  it('detects a running job', () => {
    expect(anyRunning([{ ...base, state: 'paused' }, { ...base }])).toBe(true)
    expect(anyRunning([{ ...base, state: 'completed' }])).toBe(false)
    expect(anyRunning([])).toBe(false)
  })
})
