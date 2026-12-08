import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react'
import { NewEntryModal } from './NewEntryModal'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}))

const mockMkdir = vi.fn()
const mockWriteText = vi.fn()
vi.mock('../../api/client', () => ({
  localMkdir: (...args: unknown[]) => mockMkdir(...args),
  localWriteText: (...args: unknown[]) => mockWriteText(...args),
}))

afterEach(() => {
  cleanup()
  mockMkdir.mockReset()
  mockWriteText.mockReset()
})

describe('NewEntryModal', () => {
  it('creates a new folder via localMkdir', async () => {
    mockMkdir.mockResolvedValue({ created: 'Docs', path: 'Docs' })
    const onCreated = vi.fn()
    const onClose = vi.fn()

    render(<NewEntryModal mode="folder" mount="Data" parentPath="" onClose={onClose} onCreated={onCreated} />)
    fireEvent.change(screen.getByPlaceholderText('local.newEntry.folderPlaceholder'), { target: { value: 'Docs' } })
    fireEvent.click(screen.getByText('local.newEntry.create'))

    await waitFor(() => expect(mockMkdir).toHaveBeenCalledWith('Data', '', 'Docs'))
    expect(onCreated).toHaveBeenCalled()
    expect(onClose).toHaveBeenCalled()
  })

  it('creates a new markdown file using preset via localWriteText', async () => {
    mockWriteText.mockResolvedValue({ path: 'sub/untitled.md', size: 16, modTime: '2026-01-01T00:00:00Z' })
    const onCreated = vi.fn()

    render(<NewEntryModal mode="file" mount="Data" parentPath="sub" onClose={vi.fn()} onCreated={onCreated} />)
    fireEvent.click(screen.getByText('Markdown (.md)'))
    fireEvent.click(screen.getByText('local.newEntry.create'))

    await waitFor(() => expect(mockWriteText).toHaveBeenCalledWith('Data', 'sub/untitled.md', '# New Document\n\n', { createOnly: true }))
    expect(onCreated).toHaveBeenCalledWith(expect.objectContaining({ name: 'untitled.md', path: 'sub/untitled.md' }))
  })
})
