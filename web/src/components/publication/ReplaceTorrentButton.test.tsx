import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosResponse } from 'axios'
import i18n from '../../lib/i18n'
import { api } from '../../api/http'
import { ReplaceTorrentButton } from './ReplaceTorrentButton'

const pack = { infoHash: 'a/b', accountId: 'acct', logicalId: 'lib' }
const file = new File(['d'], 'new.torrent')

function refusal(error: string) {
  return new AxiosError('x', '400', undefined, undefined, { data: { error } } as AxiosResponse)
}

async function send() {
  render(<ReplaceTorrentButton pack={pack} disabled={false} />)
  await userEvent.upload(screen.getByLabelText('Escolher o novo arquivo .torrent'), file)
}

beforeEach(() => i18n.changeLanguage('pt-BR'))
afterEach(() => { cleanup(); vi.restoreAllMocks() })

it('sends the picked .torrent for the pack and says what happens next', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: { undone: false } })
  await send()
  expect((await screen.findByRole('status')).textContent).toContain('Novo .torrent salvo')
  const [url, form] = post.mock.calls[0] as [string, FormData]
  expect(url).toBe('/publication/packs/a%2Fb/torrent')
  expect([form.get('accountId'), form.get('logicalId'), (form.get('file') as File).name]).toEqual(['acct', 'lib', 'new.torrent'])
})

it('says that the original came back', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ data: { undone: true } })
  await send()
  expect((await screen.findByRole('status')).textContent).toContain('original')
})

it.each([
  ['this .torrent does not describe the same files', 'ele não descreve os mesmos arquivos deste pacote.'],
  ['https://tracker.test/private-token', 'não foi possível salvar'],
])('explains the refusal %s', async (error, text) => {
  vi.spyOn(api, 'post').mockRejectedValue(refusal(error))
  await send()
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain(text)
  expect(alert.textContent).not.toContain('private-token')
})

it('opens the file picker from the button', async () => {
  const click = vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {})
  render(<ReplaceTorrentButton pack={pack} disabled={false} />)
  await userEvent.click(screen.getByRole('button', { name: /Trocar \.torrent/ }))
  expect(click).toHaveBeenCalled()
})

it.each([
  ['saved', 'salvo'],
  ['waiting', 'Aguardando'],
  ['seeding', 'Semeando'],
  ['busy', 'em uso'],
  ['incomplete', 'peças incompletas'],
  ['unavailable', 'ler os arquivos'],
  ['paused', 'pausado'],
] as const)('shows the current replacement status %s', (replacementStatus, text) => {
  const current = { ...pack, replacementStatus }
  render(<ReplaceTorrentButton pack={current} disabled={false} />)
  expect(screen.getByRole('status').textContent).toContain(text)
})

it('keeps the upload result alongside the live status until dismissed', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ data: { undone: false } })
  const current = { ...pack, replacementStatus: 'busy' as const }
  const view = render(<ReplaceTorrentButton pack={current} disabled={false} />)
  await userEvent.upload(screen.getByLabelText('Escolher o novo arquivo .torrent'), file)
  expect(screen.getByRole('status').textContent).toContain('salvo')
  view.rerender(<ReplaceTorrentButton pack={{ ...current }} disabled={false} />)
  expect(screen.getByRole('status').textContent).toContain('salvo')
  expect(screen.getByText(/em uso/)).toBeTruthy()
  await userEvent.click(screen.getByRole('button', { name: 'Fechar' }))
  expect(screen.getByRole('status').textContent).toContain('em uso')
})

it('keeps a refusal across polls during and after the upload, only for this pack', async () => {
  let reject!: (error: Error) => void
  vi.spyOn(api, 'post').mockReturnValue(new Promise((_, fail) => { reject = fail }))
  const view = render(<ReplaceTorrentButton pack={pack} disabled={false} />)
  await userEvent.upload(screen.getByLabelText('Escolher o novo arquivo .torrent'), file)
  view.rerender(<ReplaceTorrentButton pack={{ ...pack }} disabled={false} />)
  reject(refusal('this .torrent does not describe the same files'))
  expect((await screen.findByRole('alert')).textContent).toContain('mesmos arquivos')
  view.rerender(<ReplaceTorrentButton pack={{ ...pack, logicalId: 'other' }} disabled={false} />)
  expect(screen.queryByRole('alert')).toBeNull()
  view.rerender(<ReplaceTorrentButton pack={{ ...pack }} disabled={false} />)
  expect(screen.getByRole('alert').textContent).toContain('mesmos arquivos')
  await userEvent.click(screen.getByRole('button', { name: 'Fechar' }))
  expect(screen.queryByRole('alert')).toBeNull()
})
