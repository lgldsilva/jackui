import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../../../lib/i18n'
import { Footer } from './Footer'
import type { Content } from './queue'

const mocks = vi.hoisted(() => ({ get: vi.fn(), status: vi.fn() }))
vi.mock('../../../api/http', () => ({ api: { get: mocks.get } }))
vi.mock('../../../api/client', () => ({ getStatus: mocks.status }))

const GB = 1024 ** 3
const known = {
  freeBytes: 5 * GB, dhtNodes: 1234, port: 'reachable',
  session: { down: 3 * GB, up: 2 * GB }, limits: { down: 2048, up: 0 },
}
const content = (activeTab = 'all') => ({
  activeTab, totalDown: 1024, totalUp: 0, totalPeers: 7, tabTorrents: { all: [] },
} as unknown as Content)
const limits = vi.fn()
const show = (admin = true, tab?: string) => <Footer content={content(tab)} selected={2} admin={admin} limits={limits}/>
const facts = () => document.querySelector('.dm-facts')
const rates = () => document.querySelector('.dm-rates')
let hidden = false
let node: unknown

beforeEach(async () => {
  await i18n.changeLanguage('pt')
  hidden = false
  node = known
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  mocks.status.mockResolvedValue({ role: 'primary' })
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/downloads/peer-port') return { data: { listen: 321, vpn: 'aligned', forwarded: 321 } }
    if (node instanceof Error) throw node
    return { data: node }
  })
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks() })

it('shows disk, DHT, connection, rates, limits and session totals', async () => {
  render(show())
  await waitFor(() => expect(facts()).toHaveTextContent('Espaço livre: 5 GB'))
  expect(facts()).toHaveTextContent('Seleção · 2 · 7 peers')
  expect(facts()).toHaveTextContent('DHT: 1.234 nós')
  expect(facts()).toHaveTextContent('Conexão: porta acessível')
  expect(facts()).toHaveTextContent('Porta principal 321 · VPN alinhada 321')
  expect(rates()).toHaveTextContent('[2 KB/s] (3 GB)')
  expect(rates()).toHaveTextContent('[∞] (2 GB)')
})

it('opens the limits from a rate, with a spoken name', async () => {
  render(show())
  const name = 'Download 1 KB/s. Limite: 2 KB/s. Desde o início do servidor: 3 GB. Alterar limites'
  fireEvent.click(await screen.findByRole('button', { name }))
  expect(limits).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('button', { name: /^Upload 0 KB\/s\. Limite: sem limite/ })).toBeVisible()
})

it('gives plain rates and no port details to whoever cannot change the limits', async () => {
  render(show(false))
  await waitFor(() => expect(rates()).toHaveTextContent('(3 GB)'))
  expect(screen.getAllByRole('button').map(b => b.getAttribute('aria-label'))).toEqual(['Detalhes da conexão'])
  expect(facts()).not.toHaveTextContent('Porta principal')
  expect(mocks.get.mock.calls.map(c => c[0])).toEqual(['/downloads/node-status'])
})

it.each([
  ['the server does not know', { ...known, freeBytes: null, dhtNodes: null, port: 'unknown' }, '(3 GB)'],
  ['the request fails', new Error('offline'), '[—] (—)'],
  ['an older server answers something else', [], '[—] (—)'],
])('says unknown, never zero, when %s', async (_, answer, totals) => {
  node = answer
  render(show())
  await waitFor(() => expect(rates()).toHaveTextContent(totals))
  expect(facts()).toHaveTextContent('Espaço livre: desconhecido')
  expect(facts()).toHaveTextContent('DHT: desconhecido')
  expect(facts()).toHaveTextContent('Conexão: desconhecida')
  expect(facts()?.querySelector('.dm-risk')).toBeNull()
})

it('marks an empty DHT and a closed port', async () => {
  node = { ...known, freeBytes: 0, dhtNodes: 0, port: 'unreachable' }
  render(show(false))
  await waitFor(() => expect(facts()).toHaveTextContent('Conexão: porta inacessível'))
  expect(facts()).toHaveTextContent('Espaço livre: 0 B')
  expect([...document.querySelectorAll('.dm-risk')].map(e => e.textContent)).toEqual(['DHT: 0 nós', 'Conexão: porta inacessível'])
})

it('leaves the totals of another server out on an edge node', async () => {
  mocks.status.mockResolvedValue({ role: 'edge' })
  render(show())
  await waitFor(() => expect(facts()).toHaveTextContent('DHT: 1.234'))
  expect(document.querySelector('.dm-totals')).toBeNull()
  expect(rates()).toHaveTextContent('1 KB/s')
})

it('asks the role again only until it is known', async () => {
  mocks.status.mockRejectedValueOnce(new Error('offline'))
  const view = render(show())
  await waitFor(() => expect(facts()).toHaveTextContent('DHT: 1.234'))
  expect(document.querySelector('.dm-totals')).toBeNull()
  view.rerender(show(true, 'network'))
  await waitFor(() => expect(document.querySelector('.dm-totals')).not.toBeNull())
  view.rerender(show(true, 'all'))
  await waitFor(() => expect(mocks.get).toHaveBeenCalledTimes(6))
  expect(mocks.status).toHaveBeenCalledTimes(2)
})

it('polls on one timer and stops while the tab is hidden', async () => {
  vi.useFakeTimers()
  const view = render(show(false))
  await act(() => vi.advanceTimersByTimeAsync(30_000))
  expect(mocks.get).toHaveBeenCalledTimes(2)
  hidden = true
  act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  view.rerender(show(false, 'network'))
  await act(() => vi.advanceTimersByTimeAsync(120_000))
  expect(mocks.get).toHaveBeenCalledTimes(2)
  hidden = false
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(mocks.get).toHaveBeenCalledTimes(3)
})

it('ignores an answer overtaken by a newer one', async () => {
  let answer: (v: { data: unknown }) => void = () => undefined
  mocks.get.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
  const view = render(show(false))
  view.rerender(show(false, 'network'))
  await waitFor(() => expect(facts()).toHaveTextContent('DHT: 1.234'))
  await act(async () => { answer({ data: { ...known, dhtNodes: 1 } }) })
  expect(facts()).toHaveTextContent('DHT: 1.234')
})

it('folds everything but the rates on a narrow screen', () => {
  render(show())
  const button = screen.getByRole('button', { name: 'Detalhes da conexão' })
  expect(button).toHaveAttribute('aria-expanded', 'false')
  expect(document.getElementById(button.getAttribute('aria-controls') ?? '')).toBe(facts())
  fireEvent.click(button)
  expect(button).toHaveAttribute('aria-expanded', 'true')
  expect(document.querySelector('footer')).toHaveAttribute('data-open', 'true')
  const css = readFileSync('src/components/downloads/manager/footer.css', 'utf8')
  expect(css).toContain('.dm footer[data-open=false] :is(.dm-facts,.dm-totals) {display:none}')
  expect(css).toMatch(/pointer:coarse\) \{\s*\.dm footer button \{min-width:44px;min-height:44px\}/)
  expect(css).not.toMatch(/position:\s*(fixed|absolute|sticky)/)
})
