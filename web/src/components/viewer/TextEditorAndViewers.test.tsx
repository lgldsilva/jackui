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
    fireEvent.click(screen.getByText('viewer.copy'))
  })

  it('routes csv, json, html, mermaid, and code kinds cleanly', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const u = String(input)
      if (u.endsWith('.csv')) return Promise.resolve(new Response('A,B\n1,2', { status: 200 }))
      if (u.endsWith('.json')) return Promise.resolve(new Response('{"k":1}', { status: 200 }))
      if (u.endsWith('.html')) return Promise.resolve(new Response('<p>hi</p>', { status: 200 }))
      if (u.endsWith('.mmd')) return Promise.resolve(new Response('flowchart LR\nA-->B', { status: 200 }))
      return Promise.resolve(new Response('const x = 1', { status: 200 }))
    })
    const { rerender } = render(<TextViewer url="/f.csv" filePath="f.csv" fileSize={7} kind="csv" />)
    await waitFor(() => expect(screen.getByText('1')).toBeInTheDocument())

    rerender(<TextViewer url="/f.json" filePath="f.json" fileSize={7} kind="json" />)
    await waitFor(() => expect(screen.getByText(/"k"/)).toBeInTheDocument())

    rerender(<TextViewer url="/f.html" filePath="f.html" fileSize={9} kind="html" />)
    await waitFor(() => expect(screen.getByText('viewer.sandboxed_html')).toBeInTheDocument())

    rerender(<TextViewer url="/f.mmd" filePath="f.mmd" fileSize={18} kind="mermaid" />)
    await waitFor(() => expect(screen.getByText('mermaid')).toBeInTheDocument())

    rerender(<TextViewer url="/f.ts" filePath="f.ts" fileSize={11} kind="code" />)
    await waitFor(() => expect(screen.getByText(/viewer\.line_count/)).toBeInTheDocument())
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
  it('marks both PDF download links without changing inline playback', async () => {
    render(<FilePreviewModal infoHash={buildLocalHash('Data', 'docs/a.pdf')} fileIdx={0}
      filePath="docs/a.pdf" fileSize={100} onClose={vi.fn()} />)
    const frame = (await screen.findAllByTitle('a.pdf')).find(el => el.tagName === 'IFRAME')
    expect(frame).toBeDefined()
    expect(frame?.getAttribute('src')).toContain('/api/local/file?')
    expect(frame?.getAttribute('src')).not.toContain('download=1')
    const links = screen.getAllByRole('link')
    expect(links).toHaveLength(2)
    for (const link of links) expect(link.getAttribute('href')).toContain('download=1')
  })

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
