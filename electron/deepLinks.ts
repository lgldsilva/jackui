// magnet:/jackui: links handed to the app by the system. Kept free of Electron
// imports so it can be tested with plain Node.

const MAX_WAITING = 50

// toMagnet maps a deep link to a magnet, or null for anything else. The
// renderer validates it: this only decides what is worth forwarding.
export function toMagnet(url: string): string | null {
  const magnet = url.replace(/^jackui:\/{2,3}/i, 'magnet:')
  return /^magnet:/i.test(magnet) ? magnet : null
}

// Windows and Linux pass the link as a command-line argument.
export function magnetFromArgv(argv: readonly string[]): string | null {
  for (const arg of argv) {
    const magnet = toMagnet(arg)
    if (magnet) return magnet
  }
  return null
}

// DeepLinkInbox holds links while no page is listening: the one that launched
// the app arrives before the window exists, and a reload drops the listener.
export class DeepLinkInbox {
  private waiting: string[] = []
  private ready = false

  constructor(private readonly send: (magnet: string) => void) {}

  deliver(magnet: string): void {
    if (this.ready) this.send(magnet)
    else if (this.waiting.length < MAX_WAITING) this.waiting.push(magnet)
  }

  listening(): void {
    this.ready = true
    const held = this.waiting
    this.waiting = []
    held.forEach((magnet) => this.send(magnet))
  }

  pageLeft(): void {
    this.ready = false
  }
}
