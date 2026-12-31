import { describe, it, expect, afterEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import { FilesErrorNotice } from './FilesErrorNotice'
import '../test-setup'

afterEach(cleanup)

describe('FilesErrorNotice', () => {
  it('announces the error as an alert without retry', () => {
    render(<FilesErrorNotice error="metadata failed" />)
    expect(screen.getByRole('alert')).toHaveTextContent('metadata failed')
  })

  it('announces the error as an alert with retry', () => {
    render(<FilesErrorNotice error="metadata failed" onRetry={() => {}} />)
    expect(screen.getByRole('alert')).toHaveTextContent('metadata failed')
  })
})
