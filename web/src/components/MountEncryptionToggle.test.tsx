import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '../test-setup'
import MountEncryptionToggle from './MountEncryptionToggle'

afterEach(cleanup)

function setup(props: { checked: boolean; lockedOn: boolean; canEncrypt: boolean }) {
  const onChange = vi.fn()
  render(<MountEncryptionToggle {...props} onChange={onChange} />)
  return { onChange, toggle: screen.getByRole('switch') }
}

describe('MountEncryptionToggle', () => {
  it('turns on when the node can encrypt', async () => {
    const { onChange, toggle } = setup({ checked: false, lockedOn: false, canEncrypt: true })
    expect(toggle).toBeEnabled()
    expect(screen.getByText(/only new writes are encrypted/i)).toBeInTheDocument()
    await userEvent.click(toggle)
    expect(onChange).toHaveBeenCalledWith(true)
  })

  it('is disabled with an explanation when the master key is missing', () => {
    const { toggle } = setup({ checked: false, lockedOn: false, canEncrypt: false })
    expect(toggle).toBeDisabled()
    expect(toggle).toHaveAccessibleDescription(/JACKUI_ATREST_MASTER_KEY/)
  })

  it('shows a persisted encrypted mount locked on', () => {
    const { toggle } = setup({ checked: true, lockedOn: true, canEncrypt: true })
    expect(toggle).toBeChecked()
    expect(toggle).toBeDisabled()
    expect(toggle).toHaveAccessibleDescription(/cannot be turned off/i)
    expect(screen.queryByRole('note')).toBeNull()
  })

  it('warns before saving a new ON and can still be undone', async () => {
    const { onChange, toggle } = setup({ checked: true, lockedOn: false, canEncrypt: true })
    expect(toggle).toHaveAccessibleDescription(/once saved/i)
    expect(screen.getByRole('note')).toHaveTextContent(/back up JACKUI_ATREST_MASTER_KEY/i)
    await userEvent.click(toggle)
    expect(onChange).toHaveBeenCalledWith(false)
  })
})
