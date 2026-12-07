import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import i18n from '../../lib/i18n'
import { FileListToolbar } from './FileListToolbar'

beforeAll(async () => { await i18n.changeLanguage('en-US') })
afterEach(cleanup)

type Props = Parameters<typeof FileListToolbar>[0]

function setup(over: Partial<Props> = {}) {
  const props: Props = {
    totalFiles: 10, fileFilter: '', setFileFilter: vi.fn(),
    typeCounts: { video: 6, audio: 2, other: 2 }, fileTypeFilter: 'all', setFileTypeFilter: vi.fn(),
    treeable: true, view: 'list', setView: vi.fn(), sort: 'default', setSort: vi.fn(),
    ...over,
  }
  const { container } = render(<FileListToolbar {...props} />)
  return { props, container }
}

describe('FileListToolbar', () => {
  it('type filter is one select with per-type counts', () => {
    const { props } = setup()
    const select = screen.getByDisplayValue(/\(10\)/) as HTMLSelectElement
    expect(select.options).toHaveLength(4)
    fireEvent.change(select, { target: { value: 'video' } })
    expect(props.setFileTypeFilter).toHaveBeenCalledWith('video')
  })

  it('drops the type select when there is a single file type', () => {
    const { container } = setup({ typeCounts: { video: 10, audio: 0, other: 0 } })
    expect(container.querySelectorAll('select')).toHaveLength(1) // only sort
  })

  it('hides sort in tree view and the text filter for small torrents', () => {
    const { container } = setup({ view: 'tree', totalFiles: 3 })
    expect(screen.queryByRole('textbox')).toBeNull()
    expect([...container.querySelectorAll('select')].some(s => s.querySelector('option[value="size-desc"]'))).toBe(false)
  })

  it('switches list/tree', () => {
    const { props } = setup()
    fireEvent.click(screen.getByRole('button', { name: /tree/i }))
    expect(props.setView).toHaveBeenCalledWith('tree')
  })
})
