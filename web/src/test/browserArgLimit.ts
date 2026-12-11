import { beforeAll, afterAll } from 'vitest'

// The vitest worker runs with a bigger stack than a browser tab, so spreading
// ~10^5 items into call arguments (`out.push(...big)`) can pass here yet crash
// in Chrome (#397). useBrowserArgLimit emulates the browser inside the calling
// describe block: push/unshift with more than `limit` arguments throw like the
// engine does. A plain patch, not vi.spyOn — recording every push recurses.
export function useBrowserArgLimit(limit = 10_000): void {
  const realPush = Array.prototype.push
  const realUnshift = Array.prototype.unshift
  const guard = (real: (...items: unknown[]) => number) =>
    function (this: unknown[], ...items: unknown[]): number {
      if (items.length > limit) throw new RangeError('Maximum call stack size exceeded')
      return real.apply(this, items)
    }
  beforeAll(() => {
    Array.prototype.push = guard(realPush)
    Array.prototype.unshift = guard(realUnshift)
  })
  afterAll(() => {
    Array.prototype.push = realPush
    Array.prototype.unshift = realUnshift
  })
}
