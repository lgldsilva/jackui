// viewerKind — single seam for "what can the universal viewer open?".
// Extension allowlists (never sniffing): a file from a torrent is hostile by
// default, so each kind maps to a renderer that treats content as inert data.

export type ViewerKind =
  | 'text'
  | 'code'
  | 'markdown'
  | 'mermaid'
  | 'csv'
  | 'json'
  | 'html'
  | 'image'
  | 'pdf'
  | 'comic'
  | 'archive'
  | 'epub'
  | 'unknown'

const MARKDOWN_EXTS = new Set(['md', 'markdown', 'mdx'])
const MERMAID_EXTS = new Set(['mmd', 'mermaid'])
const CSV_EXTS = new Set(['csv', 'tsv'])
const JSON_EXTS = new Set(['json'])
const HTML_EXTS = new Set(['html', 'htm', 'xhtml'])

const CODE_EXTS = new Set([
  'xml', 'yaml', 'yml', 'ini', 'conf', 'cfg', 'toml', 'env', 'properties',
  'py', 'js', 'mjs', 'ts', 'tsx', 'jsx', 'go', 'rs', 'rb', 'php', 'java', 'kt',
  'c', 'h', 'cpp', 'hpp', 'cs', 'swift', 'lua', 'pl', 'sql',
  'sh', 'bash', 'zsh', 'bat', 'cmd', 'ps1',
  'css', 'scss', 'less', 'svelte', 'vue',
  'diff', 'patch', 'dockerfile', 'makefile',
])

const PLAIN_TEXT_EXTS = new Set([
  'txt', 'rst', 'tex', 'nfo', 'diz', 'info', 'log',
  'srt', 'vtt', 'ass', 'ssa', 'sub', 'smi',
  'cue', 'sfv', 'md5', 'sha1', 'sha256', 'm3u', 'm3u8', 'pls',
  'lock', 'gitignore', 'editorconfig', 'readme', 'license',
])

const IMAGE_EXTS = new Set([
  'jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'avif', 'svg', 'ico',
  'heic', 'heif', 'tif', 'tiff', 'jxl',
])
const HEIC_LIKE_EXTS = new Set(['heic', 'heif', 'tif', 'tiff'])
const PDF_EXTS = new Set(['pdf'])
const COMIC_EXTS = new Set(['cbz', 'cbr'])
const ARCHIVE_EXTS = new Set(['zip', 'tar', 'rar', 'tgz'])
const EPUB_EXTS = new Set(['epub'])

// Basenames without extension that are still readable text.
const TEXT_BASENAMES = new Set(['readme', 'license', 'changelog', 'authors', 'install', 'news', 'copying', 'notice', 'makefile', 'dockerfile'])

const EXT_KIND_MAP: Record<string, ViewerKind> = {}
for (const e of MARKDOWN_EXTS) EXT_KIND_MAP[e] = 'markdown'
for (const e of MERMAID_EXTS) EXT_KIND_MAP[e] = 'mermaid'
for (const e of CSV_EXTS) EXT_KIND_MAP[e] = 'csv'
for (const e of JSON_EXTS) EXT_KIND_MAP[e] = 'json'
for (const e of HTML_EXTS) EXT_KIND_MAP[e] = 'html'
for (const e of CODE_EXTS) EXT_KIND_MAP[e] = 'code'
for (const e of PLAIN_TEXT_EXTS) EXT_KIND_MAP[e] = 'text'
for (const e of IMAGE_EXTS) EXT_KIND_MAP[e] = 'image'
for (const e of PDF_EXTS) EXT_KIND_MAP[e] = 'pdf'
for (const e of COMIC_EXTS) EXT_KIND_MAP[e] = 'comic'
for (const e of ARCHIVE_EXTS) EXT_KIND_MAP[e] = 'archive'
for (const e of EPUB_EXTS) EXT_KIND_MAP[e] = 'epub'

export function detectViewerKind(path: string): ViewerKind {
  const lowered = path.toLowerCase()
  if (lowered.endsWith('.tar.gz')) return 'archive'
  const base = lowered.split('/').at(-1) ?? lowered
  const lastDot = base.lastIndexOf('.')
  if (lastDot <= 0) {
    return TEXT_BASENAMES.has(base) ? 'text' : 'unknown'
  }
  return EXT_KIND_MAP[base.slice(lastDot + 1)] ?? 'unknown'
}

// isViewable: should the UI offer the eye/preview affordance for this file?
export function isViewable(path: string): boolean {
  return detectViewerKind(path) !== 'unknown'
}

export function isHeicLike(path: string): boolean {
  const base = path.toLowerCase().split('/').at(-1) ?? ''
  const dot = base.lastIndexOf('.')
  return dot > 0 && HEIC_LIKE_EXTS.has(base.slice(dot + 1))
}

const EDITABLE_KINDS = new Set<ViewerKind>(['text', 'code', 'markdown', 'mermaid', 'csv', 'json', 'html'])

export function isEditableTextKind(kind: ViewerKind): boolean {
  return EDITABLE_KINDS.has(kind)
}

// isNfoLike: candidates for CP437 decoding (classic scene NFO ASCII art).
export function isNfoLike(path: string): boolean {
  const lowered = path.toLowerCase()
  return lowered.endsWith('.nfo') || lowered.endsWith('.diz')
}
