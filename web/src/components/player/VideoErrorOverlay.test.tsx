import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { buildLocalHash, type TorrentInfo } from '../../api/client'
import i18n from '../../lib/i18n'
import type { FailureCause, PlaybackFailure } from './playbackFailure'
import { VideoErrorOverlay } from './VideoErrorOverlay'

const MB = 1024 * 1024
const torrent = (peers: number, downloaded: number, infoHash = 'a'.repeat(40)) => ({
  infoHash, name: 'n', peers, downRate: 2048, files: [{ index: 0, path: 'a.mkv', size: 100 * MB, downloaded }],
}) as unknown as TorrentInfo

const show = (info: TorrentInfo | null, diag: { failure?: PlaybackFailure; isTranscoded?: boolean } = {}) => {
  const onRetry = vi.fn()
  render(<VideoErrorOverlay info={info} selectedFile={0} lastErrorDiag={diag} videoDiagnostic={() => ({})} onRetry={onRetry} />)
  return onRetry
}
const expectCause = (cause: FailureCause) => expect(screen.getByText(i18n.t(`player.failure.${cause}.title`))).toBeTruthy()

afterEach(cleanup)

describe('VideoErrorOverlay', () => {
  const local = torrent(0, 0, buildLocalHash('mount', 'a.mkv'))
  const complete = torrent(0, 100 * MB)

  it.each([
    ['local file', local],
    ['finished download', complete],
  ])('never blames the swarm for a %s', (_name, info) => {
    show(info)
    expectCause('format')
    cleanup()
    show(info, { isTranscoded: true })
    expectCause('conversion')
    cleanup()
    show(info, { failure: { reason: 'no_seeds' } })
    expectCause('conversion')
    cleanup()
    show(info, { failure: { reason: 'timeout' } })
    expectCause('noAnswer')
  })

  it.each<[string, TorrentInfo | null, PlaybackFailure | undefined, FailureCause]>([
    ['no peers', torrent(0, 50 * MB), undefined, 'noSeeds'],
    ['little data', torrent(3, MB), undefined, 'tooSlow'],
    ['enough data', torrent(3, 50 * MB), undefined, 'format'],
    ['server: no seeds', torrent(3, 50 * MB), { reason: 'no_seeds' }, 'noSeeds'],
    ['server: slow, peers just left', torrent(0, 50 * MB), { reason: 'slow_download' }, 'tooSlow'],
    ['server: conversion, no peers', torrent(0, 50 * MB), { reason: 'transcode_failed' }, 'conversion'],
    ['timeout without peers', torrent(0, 50 * MB), { reason: 'timeout' }, 'noSeeds'],
    ['timeout with peers', torrent(3, 50 * MB), { reason: 'timeout' }, 'tooSlow'],
    ['server error', torrent(0, 0), { reason: 'server', status: 500 }, 'noAnswer'],
    ['no hls.js support', torrent(0, 0), { reason: 'unsupported' }, 'unsupportedBrowser'],
    ['refused by the browser', torrent(0, 0), { reason: 'playback' }, 'playback'],
  ])('explains: %s', (_name, info, failure, cause) => {
    show(info, { failure })
    expectCause(cause)
  })

  it('says how slow it is and offers to try again', () => {
    const onRetry = show(torrent(3, MB), { failure: { reason: 'slow_download', status: 503, detail: 'manifestLoadError' } })
    expect(screen.getByRole('alert').textContent).toContain('2 KB/s')
    expect(screen.getByText(/manifestLoadError · HTTP 503/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: i18n.t('player.modal.tryAgain') }))
    expect(onRetry).toHaveBeenCalledTimes(1)
  })
})
