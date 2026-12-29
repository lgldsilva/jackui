import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, render } from '@testing-library/react'
import { useRef } from 'react'

const fake = vi.hoisted(() => {
  const state = { supported: true, attached: [] as Element[], destroyed: 0 }
  class FakeHls {
    static readonly Events = { ERROR: 'e', MANIFEST_PARSED: 'm', LEVEL_LOADED: 'l', FRAG_BUFFERED: 'f' }
    static isSupported() { return state.supported }
    on() {}
    loadSource() {}
    attachMedia(el: Element) { state.attached.push(el) }
    destroy() { state.destroyed++ }
  }
  return { state, FakeHls }
})
vi.mock('hls.js', () => ({ default: fake.FakeHls }))
vi.mock('./hlsAudioTracks', () => ({ wireHlsAudioSubs: () => {} }))
vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

import { useHlsJs } from './useHlsJs'

const onFailure = vi.fn()
function Player({ failed }: { readonly failed: boolean }) {
  const videoRef = useRef<HTMLVideoElement>(null)
  useHlsJs({ videoRef, streamURL: '/m.m3u8', enabled: true, paused: failed, fileProgress: 0, onFailure })
  return failed ? null : <video ref={videoRef}><track kind="captions" /></video>
}
const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

beforeEach(() => { Object.assign(fake.state, { supported: true, attached: [], destroyed: 0 }); onFailure.mockClear() })
afterEach(cleanup)

it('"Try again" attaches to the new element although the URL is the same', async () => {
  const { rerender, container } = render(<Player failed={false} />)
  await settle()
  expect(fake.state.attached).toEqual([container.querySelector('video')])
  rerender(<Player failed />)
  expect(fake.state.destroyed).toBe(1)
  rerender(<Player failed={false} />)
  await settle()
  expect(fake.state.attached).toHaveLength(2)
  expect(fake.state.attached[1]).toBe(container.querySelector('video'))
})

it('says so when the browser cannot run hls.js', async () => {
  fake.state.supported = false
  render(<Player failed={false} />)
  await settle()
  expect(onFailure).toHaveBeenCalledWith({ reason: 'unsupported' })
  expect(fake.state.attached).toEqual([])
})
