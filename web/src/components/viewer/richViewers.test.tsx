import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import CsvViewer, { parseDelimited } from './CsvViewer'
import JsonViewer from './JsonViewer'
import MarkdownViewer from './MarkdownViewer'
import HtmlSandboxViewer from './HtmlSandboxViewer'

afterEach(cleanup)

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, opts?: Record<string, unknown>) => opts ? `${k}:${JSON.stringify(opts)}` : k }),
}))

describe('CsvViewer', () => {
  it('parses quoted CSV fields and renders filterable table', () => {
    const csv = 'Name,Role\n"Silva, Ana",Admin\nBob,User\n'
    const rows = parseDelimited(csv, ',')
    expect(rows).toEqual([
      ['Name', 'Role'],
      ['Silva, Ana', 'Admin'],
      ['Bob', 'User'],
    ])

    render(<CsvViewer content={csv} />)
    expect(screen.getByText('Silva, Ana')).toBeInTheDocument()
    expect(screen.getByText('Bob')).toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText('viewer.filter_rows'), { target: { value: 'Bob' } })
    expect(screen.queryByText('Silva, Ana')).not.toBeInTheDocument()
    expect(screen.getByText('Bob')).toBeInTheDocument()
  })
})

describe('JsonViewer', () => {
  it('renders interactive tree and toggles raw view', () => {
    render(<JsonViewer content='{"project":"jackui","count":3}' />)
    expect(screen.getByText(/"project"/)).toBeInTheDocument()
    expect(screen.getByText('"jackui"')).toBeInTheDocument()
    fireEvent.click(screen.getByText('viewer.raw'))
    expect(screen.getByText(/"count": 3/)).toBeInTheDocument()
  })

  it('falls back cleanly on invalid JSON', () => {
    render(<JsonViewer content='{broken json' />)
    expect(screen.getByText('{broken json')).toBeInTheDocument()
  })
})

describe('MarkdownViewer', () => {
  it('renders GFM headings/lists, code blocks, links, toggles raw, and neutralizes raw script tags', () => {
    const md = '# Title\n\n- item 1\n\n[link](https://example.com)\n\n`inline`\n\n```ts\nconst a = 1\n```\n\n<script>window.__xss=1</script>'
    const { container } = render(<MarkdownViewer content={md} />)
    expect(screen.getByRole('heading', { level: 1, name: 'Title' })).toBeInTheDocument()
    expect(screen.getByText('item 1')).toBeInTheDocument()
    expect(screen.getByText('inline')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'link' })).toHaveAttribute('target', '_blank')
    expect(container.querySelector('script')).toBeNull()
    fireEvent.click(screen.getByText('viewer.raw'))
    expect(screen.getByText(/# Title/)).toBeInTheDocument()
  })
})

describe('HtmlSandboxViewer', () => {
  it('renders HTML inside a strictly sandboxed iframe', () => {
    const { container } = render(<HtmlSandboxViewer content="<h1>Hi</h1><script>alert(1)</script>" title="test.html" />)
    const iframe = container.querySelector('iframe')
    expect(iframe).not.toBeNull()
    expect(iframe?.getAttribute('sandbox')).toBe('')
  })
})
