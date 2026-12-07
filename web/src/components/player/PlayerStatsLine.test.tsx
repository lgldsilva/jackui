import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import type { TorrentInfo } from '../../api/stream-types'
import i18n from '../../lib/i18n'
import { PlayerStatsLine } from './PlayerStatsLine'

beforeAll(async () => { await i18n.changeLanguage('en-US') })
afterEach(cleanup)

const info: TorrentInfo = {
  infoHash: 'a'.repeat(40), name: 'Show', totalSize: 2048, files: [],
  peers: 7, seeders: 3, downRate: 0, upRate: 0, progress: 0.25, primaryFile: 0,
}

describe('PlayerStatsLine', () => {
  it('shows progress and buffer ahead', () => {
    render(<PlayerStatsLine info={info} currentFile={null} currentTime={10} duration={100} bufferedEnd={40} formatTime={s => `${s}s`} />)
    expect(screen.getByText('25.0%', { exact: false })).toBeInTheDocument()
    expect(screen.getByText('+30s')).toBeInTheDocument()
  })

  it('the mobile toggle reveals the secondary stats', () => {
    render(<PlayerStatsLine info={info} currentFile={null} currentTime={0} duration={0} bufferedEnd={0} formatTime={s => `${s}s`} />)
    const toggle = screen.getByRole('button', { name: 'More details' })
    const swarm = screen.getByTitle('Seeders / peers')
    expect(swarm.className).toContain('hidden sm:inline-flex')
    fireEvent.click(toggle)
    expect(swarm.className).not.toContain('hidden')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
  })
})
