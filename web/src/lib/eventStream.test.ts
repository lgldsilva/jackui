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
