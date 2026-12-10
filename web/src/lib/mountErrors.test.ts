import { describe, expect, it } from 'vitest'
import { errorCode, mountSaveErrorMessage } from './mountErrors'

const t = (k: string) => `T(${k})`
const axiosErr = (data: unknown) => ({ response: { data }, message: 'Request failed with status code 400' })

describe('errorCode', () => {
  it('reads the code member of the error envelope', () => {
    expect(errorCode(axiosErr({ error: 'x', code: 'encrypt_disable_blocked' }))).toBe('encrypt_disable_blocked')
  })
  it('ignores a missing, empty or non-string code', () => {
    expect(errorCode(axiosErr({ error: 'x' }))).toBeUndefined()
    expect(errorCode(axiosErr({ code: '' }))).toBeUndefined()
    expect(errorCode(axiosErr({ code: 42 }))).toBeUndefined()
    expect(errorCode(null)).toBeUndefined()
    expect(errorCode(new Error('boom'))).toBeUndefined()
  })
})

describe('mountSaveErrorMessage', () => {
  it('translates encrypt_requires_master_key', () => {
    expect(mountSaveErrorMessage(axiosErr({ error: 'raw', code: 'encrypt_requires_master_key' }), t))
      .toBe('T(mounts.err_encrypt_requires_master_key)')
  })
  it('translates encrypt_disable_blocked', () => {
    expect(mountSaveErrorMessage(axiosErr({ error: 'raw', code: 'encrypt_disable_blocked' }), t))
      .toBe('T(mounts.err_encrypt_disable_blocked)')
  })
  it('falls back to the backend message for other codes', () => {
    expect(mountSaveErrorMessage(axiosErr({ error: 'duplicate mount name: A', code: 'bad_request' }), t))
      .toBe('duplicate mount name: A')
  })
  it('falls back to the error message without a response', () => {
    expect(mountSaveErrorMessage(new Error('network down'), t)).toBe('network down')
  })
})
