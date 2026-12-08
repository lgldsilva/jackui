import { describe, it, expect } from 'vitest'
import { detectViewerKind, isEditableTextKind, isHeicLike, isNfoLike, isViewable } from './viewerKind'

describe('viewerKind', () => {
  it('detects images including HEIC/HEIF/TIFF/JXL', () => {
    for (const p of ['photo.jpg', 'IMG_001.HEIC', 'shot.heif', 'scan.tiff', 'pic.webp', 'icon.svg', 'a.jxl']) {
      expect(detectViewerKind(p)).toBe('image')
      expect(isViewable(p)).toBe(true)
    }
    expect(isHeicLike('IMG_001.HEIC')).toBe(true)
    expect(isHeicLike('shot.heif')).toBe(true)
    expect(isHeicLike('scan.tiff')).toBe(true)
    expect(isHeicLike('photo.jpg')).toBe(false)
  })

  it('detects rich text formats (markdown, mermaid, csv, json, html, code, plain text)', () => {
    expect(detectViewerKind('README.md')).toBe('markdown')
    expect(detectViewerKind('guide.markdown')).toBe('markdown')
    expect(detectViewerKind('arch.mmd')).toBe('mermaid')
    expect(detectViewerKind('flow.mermaid')).toBe('mermaid')
    expect(detectViewerKind('sales.csv')).toBe('csv')
    expect(detectViewerKind('data.tsv')).toBe('csv')
    expect(detectViewerKind('config.json')).toBe('json')
    expect(detectViewerKind('page.html')).toBe('html')
    expect(detectViewerKind('main.go')).toBe('code')
    expect(detectViewerKind('app.tsx')).toBe('code')
    expect(detectViewerKind('release.nfo')).toBe('text')
    expect(detectViewerKind('README')).toBe('text')
    expect(isNfoLike('release.NFO')).toBe(true)
  })

  it('detects containers and documents', () => {
    expect(detectViewerKind('manual.pdf')).toBe('pdf')
    expect(detectViewerKind('issue.cbz')).toBe('comic')
    expect(detectViewerKind('backup.tar.gz')).toBe('archive')
    expect(detectViewerKind('book.epub')).toBe('epub')
    expect(detectViewerKind('movie.mkv')).toBe('unknown')
  })

  it('identifies editable text kinds', () => {
    expect(isEditableTextKind('markdown')).toBe(true)
    expect(isEditableTextKind('mermaid')).toBe(true)
    expect(isEditableTextKind('code')).toBe(true)
    expect(isEditableTextKind('csv')).toBe(true)
    expect(isEditableTextKind('json')).toBe(true)
    expect(isEditableTextKind('text')).toBe(true)
    expect(isEditableTextKind('image')).toBe(false)
    expect(isEditableTextKind('pdf')).toBe(false)
  })
})
