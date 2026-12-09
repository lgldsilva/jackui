import type { DownloadEntry, TorrentInfo } from '../../api/client'

// 'archived' lists ONLY archived items (downloads and Drive publications);
// every other tab, 'all' included, leaves them out.
export type Tab = 'all' | 'downloading' | 'paused' | 'completed' | 'failed' | 'archived' | 'network'
// Allowed tab values for the ?tab= URL param (validated by useEnumQueryParam).
export const DOWNLOAD_TABS: readonly Tab[] = ['all', 'downloading', 'paused', 'completed', 'failed', 'archived', 'network']

// Per-tab lookups shared between the page and the tab-content component.
export type TabDownloads = Record<Tab, DownloadEntry[]>
export type TabTorrents = Record<Tab, TorrentInfo[]>
