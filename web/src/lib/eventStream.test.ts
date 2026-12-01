import { describe, expect, it } from 'vitest'
import { parseSSEChunk } from './eventStream'

describe('parseSSEChunk', () => {
  it('parses complete frames, skips comments, and preserves trailing partial frame', () => {
    const frames: Array<{ event: string; data: string }> = []
    const input = ': connected\n\nevent: transfers\ndata: {"changed":true}\n\nevent: downloads\ndata: {"id":1}'
    const rest = parseSSEChunk(input, (event, data) => frames.push({ event, data }))

    expect(frames).toEqual([{ event: 'transfers', data: '{"changed":true}' }])
    expect(rest).toBe('event: downloads\ndata: {"id":1}')

    const rest2 = parseSSEChunk(rest + '\n\n', (event, data) => frames.push({ event, data }))
    expect(rest2).toBe('')
    expect(frames).toEqual([
      { event: 'transfers', data: '{"changed":true}' },
      { event: 'downloads', data: '{"id":1}' },
    ])
  })
})

describe('server event connection', () => {
  it('authenticates, dispatches events, isolates listeners and disconnects on unsubscribe', async () => {
    const { vi } = await import('vitest')
    const { waitFor } = await import('@testing-library/react')
    const { subscribeServerEvent, isServerEventsConnected } = await import('./eventStream')
    let stream!: ReadableStreamDefaultController<Uint8Array>
    const body = new ReadableStream<Uint8Array>({ start(controller) { stream = controller } })
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, body })
    vi.stubGlobal('fetch', fetchMock)
    localStorage.setItem('jackui:jackui.auth.access', JSON.stringify('token'))
    const received = vi.fn()
    const removeBad = subscribeServerEvent('transfers', () => { throw new Error('listener failed') })
    const removeGood = subscribeServerEvent('transfers', received)
    await waitFor(() => expect(isServerEventsConnected()).toBe(true))
    expect(fetchMock.mock.calls[0][1].headers.Authorization).toBe('Bearer token')
    stream.enqueue(new TextEncoder().encode('event: transfers\ndata: {"id":1}\n\nevent: transfers\ndata: plain\n\n'))
    await waitFor(() => expect(received).toHaveBeenCalledTimes(2))
    expect(received.mock.calls.map(([data]) => data)).toEqual([{ id: 1 }, 'plain'])
    const signal = fetchMock.mock.calls[0][1].signal as AbortSignal
    removeBad(); removeGood()
    expect(signal.aborted).toBe(true)
    expect(isServerEventsConnected()).toBe(false)
    stream.close()
    localStorage.clear()
    vi.unstubAllGlobals()
  })

  it('reconnects after a transient error while subscribed', async () => {
    const { vi } = await import('vitest')
    const { subscribeServerEvent } = await import('./eventStream')
    vi.useFakeTimers()
    const fetchMock = vi.fn().mockRejectedValue(new Error('offline'))
    vi.stubGlobal('fetch', fetchMock)
    const remove = subscribeServerEvent('downloads', () => {})
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    await vi.advanceTimersByTimeAsync(2000)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    remove()
    await vi.advanceTimersByTimeAsync(30000)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('pauses when hidden and reopens the stream when visible', async () => {
    const { vi } = await import('vitest')
    const { waitFor } = await import('@testing-library/react')
    const { subscribeServerEvent, isServerEventsConnected } = await import('./eventStream')
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    const streams: ReadableStreamDefaultController<Uint8Array>[] = []
    const fetchMock = vi.fn(() => Promise.resolve({ ok: true, body: new ReadableStream<Uint8Array>({ start(controller) { streams.push(controller) } }) }))
    vi.stubGlobal('fetch', fetchMock)
    const remove = subscribeServerEvent('downloads', () => {})
    expect(fetchMock).not.toHaveBeenCalled()
    hidden.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await waitFor(() => expect(isServerEventsConnected()).toBe(true))
    hidden.mockReturnValue(true)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(isServerEventsConnected()).toBe(false)
    hidden.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    remove()
    streams.forEach(stream => stream.close())
    hidden.mockRestore()
    vi.unstubAllGlobals()
  })

})
