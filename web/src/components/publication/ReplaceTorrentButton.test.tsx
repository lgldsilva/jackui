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
  expect((await screen.findByRole('status')).textContent).toContain('Novo .torrent aceito')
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
  ['something new', 'something new'],
])('explains the refusal %s', async (error, text) => {
  vi.spyOn(api, 'post').mockRejectedValue(refusal(error))
  await send()
  expect((await screen.findByRole('alert')).textContent).toContain(text)
})

it('opens the file picker from the button', async () => {
  const click = vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {})
  render(<ReplaceTorrentButton pack={pack} disabled={false} />)
  await userEvent.click(screen.getByRole('button', { name: /Trocar \.torrent/ }))
  expect(click).toHaveBeenCalled()
})
