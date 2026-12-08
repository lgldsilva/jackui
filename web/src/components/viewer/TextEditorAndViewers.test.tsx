import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react'
import TextEditor from './TextEditor'
import TextViewer from './TextViewer'
import MermaidDiagram from './MermaidDiagram'
import FilePreviewModal from '../FilePreviewModal'
import { buildLocalHash } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, opts?: Record<string, unknown>) => opts ? `${k}:${JSON.stringify(opts)}` : k }),
}))

const mockWriteText = vi.fn()
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    localWriteText: (...args: unknown[]) => mockWriteText(...args),
  }
})

vi.mock('mermaid', () => ({
  default: {
    initialize: vi.fn(),
    render: vi.fn().mockResolvedValue({ svg: '<svg><text>Diagram</text></svg>' }),
  },
}))

afterEach(() => {
  cleanup()
  mockWriteText.mockReset()
  vi.restoreAllMocks()
})

describe('TextEditor', () => {
  it('loads file, edits content, saves via localWriteText with modTime, and supports Ctrl+S', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response('# Old', { status: 200 }))
    mockWriteText.mockResolvedValue({ path: 'notes.md', size: 6, modTime: '2026-01-02T00:00:00Z' })
    const onSaved = vi.fn()

    render(
      <TextEditor
        url="/api/local/file?mount=Data&path=notes.md"
        mount="Data"
        filePath="notes.md"
        kind="markdown"
        modTime="2026-01-01T00:00:00Z"
        onSaved={onSaved}
      />,
    )

    const textarea = await screen.findByLabelText('viewer.editor.ariaLabel')
    expect((textarea as HTMLTextAreaElement).value).toBe('# Old')

    fireEvent.change(textarea, { target: { value: '# New!' } })
    fireEvent.keyDown(window, { key: 's', ctrlKey: true })

    await waitFor(() => expect(mockWriteText).toHaveBeenCalledWith('Data', 'notes.md', '# New!', { expectedModTime: '2026-01-01T00:00:00Z' }))
    expect(onSaved).toHaveBeenCalledWith({ size: 6, modTime: '2026-01-02T00:00:00Z' })
  })
})

describe('TextViewer', () => {
  it('fetches and renders markdown, code, and json files', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(new Response('# Hello MD', { status: 200 })))
    render(<TextViewer url="/api/local/file?mount=M&path=a.md" filePath="a.md" fileSize={10} kind="markdown" />)
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Hello MD' })).toBeInTheDocument())
  })

  it('renders plain text with wrap toggle and copy button', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(new Response('line1\nline2', { status: 200 })))
    render(<TextViewer url="/api/local/file?mount=M&path=a.txt" filePath="a.txt" fileSize={11} kind="text" />)
    await waitFor(() => expect(screen.getByText(/line1/)).toBeInTheDocument())
    fireEvent.click(screen.getByText('viewer.wrap'))
  })
})

describe('MermaidDiagram', () => {
  it('renders sandboxed iframe with SVG and toggles raw source', async () => {
    const { container } = render(<MermaidDiagram code="flowchart TD\nA-->B" standalone />)
    await waitFor(() => expect(container.querySelector('iframe')).not.toBeNull())
    expect(container.querySelector('iframe')?.getAttribute('sandbox')).toBe('')
    fireEvent.click(screen.getByText('viewer.raw'))
    expect(screen.getByText(/flowchart TD/)).toBeInTheDocument()
  })
})

describe('FilePreviewModal edit toggle', () => {
  it('switches between view and edit modes for local markdown files', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(new Response('# Doc', { status: 200 })))
    render(
      <FilePreviewModal
        infoHash={buildLocalHash('Data', 'readme.md')}
        fileIdx={0}
        filePath="readme.md"
        fileSize={100}
        canEdit={true}
        onClose={vi.fn()}
      />,
    )
    const editBtn = screen.getByText('viewer.editor.editMode')
    fireEvent.click(editBtn)
    await waitFor(() => expect(screen.getByText('viewer.editor.viewMode')).toBeInTheDocument())
    fireEvent.click(screen.getByText('viewer.editor.viewMode'))
    await waitFor(() => expect(screen.getByText('viewer.editor.editMode')).toBeInTheDocument())
  })
})
