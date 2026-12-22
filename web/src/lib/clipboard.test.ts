import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyToClipboard } from './clipboard'

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

describe('copyToClipboard', () => {
  it('uses the async clipboard API when available', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    await copyToClipboard('hello')
    expect(writeText).toHaveBeenCalledWith('hello')
  })

  it('falls back to a hidden textarea + execCommand when the API fails', async () => {
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn().mockRejectedValue(new Error('insecure')) } })
    const exec = vi.fn().mockReturnValue(true)
    Object.defineProperty(document, 'execCommand', { value: exec, configurable: true })
    await copyToClipboard('fallback')
    expect(exec).toHaveBeenCalledWith('copy')
    // The temporary textarea is removed afterwards.
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('gives the focus back after the fallback', async () => {
    vi.stubGlobal('navigator', {})
    Object.defineProperty(document, 'execCommand', { value: vi.fn(), configurable: true })
    const button = document.body.appendChild(document.createElement('button'))
    button.focus()
    await copyToClipboard('x')
    expect(document.activeElement).toBe(button)
    button.remove()
  })
})
