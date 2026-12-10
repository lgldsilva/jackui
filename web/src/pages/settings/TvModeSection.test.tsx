import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { axe } from 'jest-axe'
import TvModeSection from './TvModeSection'
import { bootstrapTvMode, getTvState } from '../../lib/tv/tvMode'

afterEach(() => {
  cleanup()
  localStorage.clear()
  bootstrapTvMode('')
})

describe('TvModeSection', () => {
  it('switches the preference and reports the live state', async () => {
    bootstrapTvMode('')
    const { container } = render(<TvModeSection />)
    const select = screen.getByRole('combobox')
    expect(select).toHaveValue('auto')
    expect(screen.getByText(/inactive|inativo/i)).toBeInTheDocument()
    fireEvent.change(select, { target: { value: 'on' } })
    expect(getTvState().enabled).toBe(true)
    expect(select).toHaveValue('on')
    expect(screen.getByText(/is active|está ativo/i)).toBeInTheDocument()
    expect(await axe(container)).toHaveNoViolations()
  })
})
