// In-memory browser push (service worker registration + PushManager) and the
// server side of it, shared by the sign-out / account-switch tests.
import { vi } from 'vitest'

export class FakeSubscription {
  constructor(readonly endpoint: string, private readonly browser: FakePushBrowser) {}

  toJSON() {
    return { endpoint: this.endpoint, keys: { p256dh: `p-${this.endpoint}`, auth: `a-${this.endpoint}` } }
  }

  unsubscribe = vi.fn(async () => {
    if (this.browser.unsubscribeFails) throw new Error('push service unreachable')
    if (this.browser.sub === this) this.browser.sub = null
    return true
  })
}

export class FakePushBrowser {
  sub: FakeSubscription | null = null
  unsubscribeFails = false
  seq = 0
  beforeGetSubscription: () => Promise<void> | undefined = () => undefined
  requestPermission = vi.fn(async () => 'granted' as NotificationPermission)
  notification = { close: vi.fn() }

  newSubscription(): FakeSubscription {
    this.seq += 1
    this.sub = new FakeSubscription(`https://push/${this.seq}`, this)
    return this.sub
  }

  subscribe = vi.fn(async () => this.sub ?? this.newSubscription())

  install(permission: NotificationPermission = 'granted') {
    const registration = {
      pushManager: { getSubscription: async () => { await this.beforeGetSubscription(); return this.sub }, subscribe: this.subscribe },
      getNotifications: async () => [this.notification],
    }
    vi.stubGlobal('PushManager', class {})
    vi.stubGlobal('Notification', { permission, requestPermission: this.requestPermission })
    Object.defineProperty(navigator, 'serviceWorker', {
      configurable: true,
      value: { getRegistration: async () => registration, register: async () => registration },
    })
  }

  // Exclusive, first come first served, per name — like the Web Locks API.
  installLocks() {
    const tails = new Map<string, Promise<unknown>>()
    const request = (name: string, ...rest: unknown[]) => {
      const fn = rest.at(-1) as () => Promise<unknown>
      const run = (tails.get(name) ?? Promise.resolve()).then(fn)
      tails.set(name, run.catch(() => {}))
      return run
    }
    Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: vi.fn(request) } })
  }

  uninstall() {
    Reflect.deleteProperty(navigator, 'locks')
    vi.unstubAllGlobals()
    Reflect.deleteProperty(navigator, 'serviceWorker')
  }
}

export async function endpointId(endpoint: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint))
  return Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('')
}
