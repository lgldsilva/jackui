import type { TFunction } from 'i18next'

const VIDEO_EXTS = new Set(['.mp4', '.m4v', '.mkv', '.avi', '.mov', '.wmv', '.webm', '.flv', '.mpeg', '.mpg', '.ts', '.m2ts'])
const AUDIO_EXTS = new Set(['.mp3', '.m4a', '.aac', '.flac', '.ogg', '.wav', '.opus'])
const HEIC_EXTS = new Set(['.heic', '.heif', '.tif', '.tiff'])
const IMAGE_EXTS = new Set([
  '.jpg', '.jpeg', '.png', '.gif', '.webp', '.bmp', '.avif', '.svg', '.ico',
  '.heic', '.heif', '.tif', '.tiff', '.jxl',
])
const DOCUMENT_EXTS = new Set([
  '.md', '.markdown', '.mmd', '.mermaid', '.txt', '.nfo', '.diz', '.log', '.rst',
  '.pdf', '.epub', '.cbz', '.cbr', '.csv', '.tsv', '.json', '.yaml', '.yml',
  '.xml', '.toml', '.ini', '.conf', '.cfg', '.html', '.htm', '.css', '.js',
  '.ts', '.tsx', '.jsx', '.go', '.py', '.rs', '.java', '.sh', '.sql', '.srt', '.vtt',
])
const ARCHIVE_EXTS = new Set(['.zip', '.tar', '.rar', '.tgz', '.gz', '.7z'])

function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i === -1 ? '' : name.slice(i).toLowerCase()
}

export function isVideo(name: string): boolean {
  return VIDEO_EXTS.has(extOf(name))
}

export function isAudio(name: string): boolean {
  return AUDIO_EXTS.has(extOf(name))
}

export function isImage(name: string): boolean {
  return IMAGE_EXTS.has(extOf(name))
}

export function isHeicLike(name: string): boolean {
  return HEIC_EXTS.has(extOf(name))
}

export function isDocument(name: string): boolean {
  return DOCUMENT_EXTS.has(extOf(name))
}

export function isArchive(name: string): boolean {
  return ARCHIVE_EXTS.has(extOf(name))
}

export function isThumbableImage(name: string): boolean {
  const ext = extOf(name)
  return IMAGE_EXTS.has(ext) && ext !== '.svg' && ext !== '.ico'
}

export function fileExtensionLabel(name: string): string {
  const ext = extOf(name)
  return ext ? ext.slice(1).toUpperCase().slice(0, 6) : ''
}

// formatCount renders a directory's child count ("12 itens" / "1 item").
export function formatCount(n: number, t: TFunction): string {
  return t(n === 1 ? 'local.browser.countItem' : 'local.browser.countItems', { count: n })
}
