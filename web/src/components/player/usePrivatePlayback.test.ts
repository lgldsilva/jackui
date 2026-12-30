import { renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import { useHeldPrivacy } from './usePrivatePlayback'

// Music goes on playing the outgoing title until the next one loads: its position and
// watch time must not go on record in between.
it('the outgoing title stays private while the next one loads', () => {
  const title = renderHook(({ playing, opening }: { playing?: string; opening: boolean }) => useHeldPrivacy(playing, opening), {
    initialProps: { playing: undefined, opening: true } as { playing?: string; opening: boolean },
  })
  expect(title.result.current).toBe(true)
  title.rerender({ playing: 'A', opening: true })
  title.rerender({ playing: 'A', opening: false })
  expect(title.result.current).toBe(true)
  title.rerender({ playing: 'B', opening: false })
  expect(title.result.current).toBe(false)
  title.rerender({ playing: 'A', opening: false })
  expect(title.result.current).toBe(false)
})
