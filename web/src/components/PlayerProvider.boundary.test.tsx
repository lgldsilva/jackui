import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PlayerModalProps } from './player/playerTypes'
import i18n from '../lib/i18n'

vi.mock('./PlayerModal', async () => {
  const React = await import('react')
  // Named (PascalCase) so rules-of-hooks recognises it as a component.
  function MockPlayerModal(_props: PlayerModalProps) {
    const [crashed, setCrashed] = React.useState(false)
    if (crashed) throw new Error('boom')
    return <div data-testid="player"><button onClick={() => setCrashed(true)}>Crash player</button></div>
  }
  return { default: MockPlayerModal }
})
vi.mock('../api/client', async (orig) => ({
  ...(await orig<typeof import('../api/client')>()),
  streamAdd: vi.fn().mockResolvedValue({}),
  libraryList: vi.fn().mockResolvedValue([]),
}))

import PlayerProvider, { usePlayer } from './PlayerProvider'

const HASH = 'a'.repeat(40)
const result = { title: 'Show', infoHash: HASH, magnetUri: `magnet:?xt=urn:btih:${HASH}` } as never
let consoleError: ReturnType<typeof vi.spyOn> | undefined

function PageProbe() { return <span data-testid="page-probe" /> }
function PlayerProbe() {
  const player = usePlayer()
  return <button onClick={() => player.playSingle(result, 0)}>Open player</button>
}

afterEach(() => {
  cleanup()
  consoleError?.mockRestore()
  consoleError = undefined
})

describe('PlayerProvider error boundary', () => {
  it('keeps the page mounted and closes the player when the player throws', async () => {
    consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    await i18n.changeLanguage('en-US')
    render(<MemoryRouter><PlayerProvider><PageProbe /><PlayerProbe /></PlayerProvider></MemoryRouter>)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Open player' })) })
    expect.soft(screen.queryByTestId('player')).toBeInTheDocument()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Crash player' })) })
    await screen.findByText('The player could not be opened')
    const closeBtn = await screen.findByRole('button', { name: 'Close' })
    expect.soft(screen.queryByTestId('page-probe')).toBeInTheDocument()
    fireEvent.click(closeBtn)
    expect.soft(screen.queryByTestId('page-probe')).toBeInTheDocument()
    expect.soft(screen.queryByTestId('player')).toBeNull()
    expect.soft(screen.queryByText('The player could not be opened')).toBeNull()
    expect.soft(screen.queryByRole('button', { name: 'Close' })).toBeNull()
  })
})
