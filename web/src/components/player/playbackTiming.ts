import { useRef } from 'react'
import { clientLog } from '../../lib/diag'

// Report only completed intervals. Never include a URL, file or user identifier.
export function usePlaybackTiming() {
  const timing = useRef({ started: 0, waiting: 0, playing: false })
  return {
    load() { timing.current = { started: performance.now(), waiting: 0, playing: false } },
    wait(paused: boolean) {
      const s = timing.current
      if (s.playing && !paused && !s.waiting) s.waiting = performance.now()
    },
    pause() { timing.current.waiting = 0 },
    play(url: string) {
      const s = timing.current
      const from = s.playing ? s.waiting : s.started
      if (from) {
        const transport = url.includes('/hls/') ? 'hls' : url.includes('/transcode/') ? 'progressive' : 'direct'
        clientLog('info', 'playback-timing', s.playing ? 'buffer' : 'first_frame',
          { transport, ms: Math.round(performance.now() - from) })
      }
      s.playing = true
      s.waiting = 0
    },
  }
}
