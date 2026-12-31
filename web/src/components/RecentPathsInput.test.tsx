import { useState } from 'react'
import { describe, it, expect, afterEach, vi } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RecentPathsInput } from './RecentPathsInput'
import '../test-setup'

afterEach(cleanup)

function ControlledField({ recent = ['/downloads/movies', '/downloads/series'] }: {
  readonly recent?: readonly string[]
}) {
  const [value, setValue] = useState('')
  return (
    <div>
      <RecentPathsInput
        id="dest-path"
        label="Destination"
        recentLabel="Recent folders"
        value={value}
        onChange={setValue}
        recentPaths={recent}
      />
      <button type="button">outside</button>
    </div>
  )
}

describe('RecentPathsInput keyboard and accessibility', () => {
  it('associates label with input, opens menu via keyboard, picks a path, and closes without reopening', async () => {
    const user = userEvent.setup()
    render(<ControlledField />)

    const input = screen.getByLabelText('Destination')
    const toggle = screen.getByRole('button', { name: 'Recent folders' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')

    await user.tab()
    expect(input).toHaveFocus()
    expect(toggle).toHaveAttribute('aria-expanded', 'true')

    await user.keyboard('{Escape}')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(input).toHaveFocus()

    await user.tab()
    expect(toggle).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')

    await user.tab()
    const option = screen.getByRole('button', { name: '/downloads/movies' })
    expect(option).toHaveFocus()

    await user.keyboard('{Enter}')
    expect(input).toHaveValue('/downloads/movies')
    expect(input).toHaveFocus()
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
  })

  it('closes the menu when focus leaves the container and stops Escape from bubbling when open', async () => {
    const user = userEvent.setup()
    const outerKey = vi.fn()
    render(
      <div role="dialog" aria-modal="true" onKeyDown={outerKey}>
        <ControlledField />
      </div>,
    )

    const input = screen.getByLabelText('Destination')
    await user.click(input)
    expect(screen.getByRole('group', { name: 'Recent folders' })).toBeInTheDocument()

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('group', { name: 'Recent folders' })).toBeNull()
    expect(outerKey).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Recent folders' }))
    expect(screen.getByRole('group', { name: 'Recent folders' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'outside' }))
    expect(screen.queryByRole('group', { name: 'Recent folders' })).toBeNull()
  })

  it('keeps Escape inside when the menu was opened by the clock from another control', async () => {
    const user = userEvent.setup()
    const outerKey = vi.fn()
    render(<div role="dialog" aria-modal="true" onKeyDown={outerKey}><ControlledField /></div>)
    screen.getByRole('button', { name: 'outside' }).focus()
    await user.click(screen.getByRole('button', { name: 'Recent folders' }))
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('group', { name: 'Recent folders' })).toBeNull()
    expect(outerKey).not.toHaveBeenCalled()
  })

  it('picks a recent path with mouse click', async () => {
    const user = userEvent.setup()
    render(<ControlledField />)

    const input = screen.getByLabelText('Destination')
    await user.click(input)
    await user.click(screen.getByRole('button', { name: '/downloads/series' }))
    expect(input).toHaveValue('/downloads/series')
    expect(screen.queryByRole('group', { name: 'Recent folders' })).toBeNull()
  })
})
