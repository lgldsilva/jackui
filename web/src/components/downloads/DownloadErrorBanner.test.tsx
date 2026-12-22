import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import i18n from '../../lib/i18n'
import { DownloadErrorBanner, stoppedByError } from './DownloadErrorBanner'

afterEach(cleanup)

const reason = 'disk full: 1.0 GB free on /downloads'

describe('DownloadErrorBanner', () => {
  it('explains an automatic pause', () => {
    render(<DownloadErrorBanner files={[{ status: 'paused', error: reason }]} />)
    expect(screen.getByText(i18n.t('downloads.page.autoPaused', { reason, interpolation: { escapeValue: false } }))).toBeTruthy()
    expect(document.body.textContent).toContain(reason)
  })

  it('shows a failure verbatim', () => {
    render(<DownloadErrorBanner files={[{ status: 'failed', error: 'no files in torrent' }]} />)
    expect(screen.getByText('no files in torrent')).toBeTruthy()
  })

  it('stays silent for a user pause and for a running row', () => {
    const { container } = render(<DownloadErrorBanner files={[{ status: 'paused', error: '' }, { status: 'downloading', error: 'stale' }]} />)
    expect(container.firstChild).toBeNull()
  })

  it('does not blame a pause on an older failure', () => {
    expect(stoppedByError([{ status: 'paused', error: 'timeout waiting for metadata' }])).toBeUndefined()
    expect(stoppedByError([{ status: 'paused', error: 'write error: input/output error' }])).toBeDefined()
  })

  it('finds the stopped file of a pack', () => {
    const files = [{ status: 'completed', error: '' }, { status: 'paused', error: reason }] as const
    expect(stoppedByError(files)).toBe(files[1])
  })
})
