import i18n from '../lib/i18n'
import { act, render, fireEvent, screen, cleanup, waitFor } from '@testing-library/react'
import { deferred } from '../lib/deferred.testutil'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import { beforeEach, afterEach, vi, it, expect } from 'vitest'
import SeriesPage from './SeriesPage'
import { SeriesLink } from '../components/SeriesLink'
import type { TmdbMatch } from '../api/tmdb'

const m = vi.hoisted(() => ({ catalog: vi.fn(), find: vi.fn(), list: vi.fn(), enqueue: vi.fn(), can: vi.fn(),
  drives: vi.fn(), pubs: vi.fn(), batch: vi.fn(), dests: vi.fn() }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../auth/permissions', () => ({ usePermissions: () => ({ can: m.can }) }))
vi.mock('../api/tmdb', () => ({ seriesCatalog: m.catalog }))
vi.mock('../lib/seriesSources', async importOriginal => ({
  ...await importOriginal<typeof import('../lib/seriesSources')>(), findSeriesSources: m.find,
}))
vi.mock('../api/publication', async importOriginal => ({
  ...await importOriginal<typeof import('../api/publication')>(), listPublicationDestinations: m.drives,
  lookupPublishedFiles: m.pubs, publishDirectBatch: m.batch, listPublicationNodes: async () => null,
}))
vi.mock('../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../api/client')>(), downloadDestinations: m.dests, downloadDestBrowse: async () => ({ dirs: [] }),
}))
vi.mock('../api/downloads', async importOriginal => ({
  ...await importOriginal<typeof import('../api/downloads')>(), lookupDownloads: m.list, downloadBatchCreate: m.enqueue,
}))

function source(hash: string, index: number, quality = '1080p') {
  return {
    info: { infoHash: hash }, result: { title: 'Blue', tracker: 'demo', quality: { resolution: quality }, audioFlags: { ptbr: true } },
    file: { index, size: 1024, path: 'Episode ' + index }, source: 'magnet-' + hash,
  }
}
const episodes = [1, 2, 3, 4].map(episode => ({ episode, season: episode === 4 ? 2 : 1, name: 'Episode ' + episode }))
const choices = [[source('a', 1), source('c', -1, '720p')], [source('a', 2)], [], [source('b', 4)]]
  .map((sources, i) => ({ sources, episode: episodes[i] }))
function page() {
  return render(<MemoryRouter initialEntries={['/series/7']}><Routes>
    <Route path="/series/:id" element={<SeriesPage />} />
  </Routes></MemoryRouter>)
}
async function preview() {
  page()
  fireEvent.click(await screen.findByText('Baixar todos'))
  await screen.findByText('Revisar downloads')
}
beforeEach(async () => {
  await i18n.changeLanguage('pt-BR')
  vi.resetAllMocks()
  m.can.mockReturnValue(true)
  m.catalog.mockResolvedValue({ id: 7, title: 'Blue', episodes })
  m.find.mockImplementation(async (_c, _signal, _progress, season) => ({
    choices: choices.filter(({ episode }) => season === undefined || episode.season === season), failedSearches: 0, failedMetadata: 0,
  }))
  m.list.mockResolvedValue([])
  m.drives.mockResolvedValue(null)
  m.pubs.mockResolvedValue([])
  m.dests.mockResolvedValue([{ name: 'Mídia', path: '/media' }])
  m.enqueue.mockImplementation(p => ({ created: p.files }))
})
afterEach(cleanup)

it('previews all seasons, skips missing sources and groups selected files by torrent only on confirmation', async () => {
  await preview()
  expect(screen.getByText('Sem fonte identificada')).toBeTruthy()
  expect(screen.getByText(/Temporada 2/)).toBeTruthy()
  expect(screen.getAllByText(/1080p · PT-BR · 1 KB/)).toHaveLength(3)
  expect(m.enqueue).not.toHaveBeenCalled()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Na fila 3/)
  expect(m.enqueue).toHaveBeenCalledTimes(2)
  expect(m.enqueue.mock.calls[0][0]).toMatchObject({ infoHash: 'a', onlyNew: true, files: [{ fileIndex: 1 }, { fileIndex: 2 }] })
})

it('keeps whole, auto, and paused entries untouched and offers explicit choices', async () => {
  m.list.mockResolvedValue([{ infoHash: 'A', fileIndex: 2, status: 'paused' }, { infoHash: 'b', fileIndex: -2 }])
  await preview()
  expect(screen.getAllByText('Já está nos downloads ou no Drive')).toHaveLength(2)
  fireEvent.click(screen.getByText('Desmarcar todos'))
  expect(screen.queryByText('Confirmar downloads')).toBeNull()
  fireEvent.click(screen.getByText('Marcar todos'))
  fireEvent.change(screen.getByRole('combobox', { name: /Fonte de/ }), { target: { value: '1' } })
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Na fila 1/)
  expect(m.enqueue.mock.calls[0][0]).toMatchObject({ infoHash: 'c', files: [{ fileIndex: -1 }] })
})

it('retries only failed groups and reports a concurrent skip', async () => {
  m.enqueue.mockRejectedValueOnce(new Error('offline'))
  await preview()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Falhas 2/)
  m.enqueue.mockResolvedValueOnce({ created: [], skipped: 2 })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findByText(/Já existentes 2/)
  expect(m.enqueue.mock.calls.map(([p]) => p.infoHash)).toEqual(['a', 'b', 'a'])
})

it('explains a rejected destination and requires a new local one only for failed episodes', async () => {
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 403, data: { error: 'download destination not permitted' } } })
  m.drives.mockResolvedValue([{ logicalId: 'Movies', accountId: 'drive' }])
  await preview()
  const picker = (await screen.findByRole('option', { name: 'Mídia' })).closest('select')!
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Falhas 2/)
  expect(screen.getAllByText('Destino recusado. Escolha outra pasta.')).toHaveLength(2)
  expect(screen.queryByText(/download destination not permitted/)).toBeNull()
  const retry = screen.getByText('Tentar novamente')
  expect(retry).toBeDisabled()
  expect(picker).toBeEnabled()
  expect(picker.querySelector('option[title="drive"]')).toBeNull()
  expect(screen.getByLabelText('Prioridade')).toBeDisabled()
  fireEvent.change(picker, { target: { value: '/media' } })
  fireEvent.click(retry)
  await screen.findByText(/Na fila 3/)
  expect(m.enqueue.mock.calls.map(([p]) => p.infoHash)).toEqual(['a', 'b', 'a'])
  expect(m.enqueue.mock.calls[2][0]).toMatchObject({ onlyNew: true, destBase: '/media', destSubdir: 'Blue/Season 01' })
})

it('allows cancelling a source lookup before queueing', async () => {
  m.find.mockImplementation((_catalog, _signal, progress) => {
    progress(1, 3)
    return new Promise(() => {})
  })
  const view = page()
  fireEvent.click(await screen.findByText('Baixar todos'))
  fireEvent.click(await screen.findByText('Cancelar'))
  expect(m.find.mock.calls[0][1].aborted).toBe(true)
  view.unmount()
  expect(m.enqueue).not.toHaveBeenCalled()
})

it('keeps discovery and the direct route closed without download permission', () => {
  m.can.mockImplementation(k => k !== 'downloads')
  render(<SeriesLink match={{ kind: 'tv', tmdbId: 7 } as TmdbMatch} />)
  page()
  expect(screen.queryByText('Ver episódios')).toBeNull()
  expect(m.catalog).not.toHaveBeenCalled()
})

it('offers retry for catalog failure and does not enqueue on unavailable list', async () => {
  m.catalog.mockRejectedValueOnce(new Error())
  m.list.mockRejectedValueOnce(new Error())
  page()
  fireEvent.click(await screen.findByText('Tentar novamente'))
  fireEvent.click(await screen.findByText('Baixar todos'))
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('Nenhum download'))
  expect(m.enqueue).not.toHaveBeenCalled()
})

it('shows an error and offers another try when no search answered', async () => {
  m.find.mockRejectedValueOnce(new Error('No search answered'))
  page()
  fireEvent.click(await screen.findByText('Baixar todos'))
  expect((await screen.findByRole('alert')).textContent).toContain('Falha ao consultar fontes')
  expect(screen.queryByText('Revisar downloads')).toBeNull()
  fireEvent.click(await screen.findByText('Baixar todos'))
  await screen.findByText('Revisar downloads')
  expect(screen.queryByRole('alert')).toBeNull()
})

it('only links series and honours every required permission', () => {
  const match = { kind: 'tv', tmdbId: 7, title: 'Blue' } as TmdbMatch
  const view = render(<SeriesLink match={match} />)
  const link = screen.getByRole('link', { name: 'Ver episódios de Blue' })
  expect(link.getAttribute('href')).toBe('/series/7')
  link.addEventListener('click', e => e.preventDefault())
  fireEvent.click(link)
  for (const permission of ['search', 'play', 'stream']) {
    m.can.mockImplementation(k => k !== permission)
    view.rerender(<SeriesLink match={match} />)
    expect(screen.queryByRole('link')).toBeNull()
  }
  m.can.mockReturnValue(true)
  view.rerender(<SeriesLink match={{ ...match, kind: 'movie' }} />)
  expect(screen.queryByRole('link')).toBeNull()
})
it('explains missing attributes and lets users leave a partial preview without downloading', async () => {
  const item = source('a', -1)
  m.find.mockResolvedValue({ failedSearches: 2, failedMetadata: 1, choices: [
    { episode: episodes[0], sources: [{ ...item, result: { title: 'Unlabelled' }, file: { index: -1, size: 0 } }] },
  ] })
  await preview()
  expect(screen.getByRole('alert').textContent).toContain('metadados 1')
  expect(screen.getByRole('combobox', { name: /Fonte de/ }).textContent).toContain('Não informado')
  const box = screen.getByRole('checkbox', { name: /S01E01/ })
  fireEvent.click(box)
  expect(screen.queryByText('Confirmar downloads')).toBeNull()
  fireEvent.click(box)
  fireEvent.click(screen.getByText('Voltar'))
  expect(screen.getByText('Baixar todos')).toBeTruthy()
  expect(m.enqueue).not.toHaveBeenCalled()
})
it('does not search without released episodes', async () => {
  m.catalog.mockResolvedValue({ title: 'Soon', episodes: [] })
  page()
  await screen.findByText(/Ainda não há episódios/)
  expect(screen.queryByText('Baixar todos')).toBeNull()
  expect(screen.queryByLabelText('Temporada')).toBeNull()
  expect(m.find).not.toHaveBeenCalled()
})

it.each([undefined, [{ episode: 1 }]])('rejects missing episode or season data (%j)', async rows => {
  m.catalog.mockResolvedValue({ id: 7, title: 'Blue', episodes: rows })
  page()
  expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível consultar as temporadas')
  expect(screen.queryByLabelText('Temporada')).toBeNull()
  expect(m.find).not.toHaveBeenCalled()
})

it('sends the show to a chosen folder, paused and with its priority', async () => {
  await preview()
  const media = await screen.findByRole('option', { name: 'Mídia' })
  fireEvent.change(media.closest('select')!, { target: { value: '/media' } })
  await screen.findByText(/Blue\/Season 01/)
  fireEvent.change(screen.getByLabelText('Início'), { target: { value: 'top' } })
  expect(screen.getByText(/à frente dos seus outros/)).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Início'), { target: { value: 'paused' } })
  fireEvent.change(screen.getByLabelText('Prioridade'), { target: { value: 'low' } })
  fireEvent.click(screen.getByLabelText('Continuar semeando ao concluir'))
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Na fila 3/)
  expect(m.enqueue.mock.calls.map(([p]) => p)).toMatchObject([
    { infoHash: 'a', paused: true, priority: 'low', seedAfter: true, destBase: '/media', destSubdir: 'Blue/Season 01' },
    { infoHash: 'b', destSubdir: 'Blue/Season 02' },
  ])
})
it('ticks one season at a time and everything again', async () => {
  await preview()
  fireEvent.click(screen.getByText('Desmarcar todos'))
  fireEvent.click(screen.getByText('Marcar ou desmarcar a temporada 2'))
  expect(screen.getByText('1 de 4 selecionados')).toBeTruthy()
  fireEvent.click(screen.getByText('Marcar ou desmarcar a temporada 2'))
  expect(screen.getByText('0 de 4 selecionados')).toBeTruthy()
  fireEvent.click(screen.getByText('Marcar todos'))
  expect(screen.getByText('3 de 4 selecionados')).toBeTruthy()
})
it('asks for a folder before retrying a torrent that has several', async () => {
  const destinations = [{ destBase: '/media', destSubdir: 'x' }, { destBase: '', destSubdir: '' }]
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409, data: { destinations } } })
  await preview()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  const pick = await screen.findByLabelText(/já baixa para mais de uma pasta/)
  const retry = screen.getByRole<HTMLButtonElement>('button', { name: 'Tentar novamente' })
  expect(retry.disabled).toBe(true)
  fireEvent.change(pick, { target: { value: '0' } })
  m.enqueue.mockImplementationOnce(p => ({ created: p.files, optionsIgnored: true }))
  fireEvent.click(retry)
  await screen.findByText(/manteve a prioridade/)
  expect(m.enqueue.mock.calls[2][0]).toMatchObject(destinations[0])
})
it('offers the default from the conflict when the other folder is refused', async () => {
  m.dests.mockResolvedValue([])
  const destinations = [{ destBase: '/gone', destSubdir: 'x' }, { destBase: '', destSubdir: '' }]
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409, data: { destinations } } })
  await preview()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  const choose = () => screen.getByLabelText(/já baixa para mais de uma pasta/)
  await screen.findByLabelText(/já baixa para mais de uma pasta/)
  fireEvent.change(choose(), { target: { value: '0' } })
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 403, data: { error: 'download destination not permitted' } } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findAllByText('Destino recusado. Escolha outra pasta.')
  expect(screen.getByText('Tentar novamente')).toBeDisabled()
  expect(choose()).not.toHaveTextContent('/gone/x')
  fireEvent.change(choose(), { target: { value: '0' } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findByText(/Na fila 3/)
  expect(m.enqueue.mock.calls[3][0]).toMatchObject({ ...destinations[1], onlyNew: true, destChosen: true })
})

it('does not restore a rejected folder choice on a later transient retry', async () => {
  const destinations = [{ destBase: '/media', destSubdir: 'x' }, { destBase: '/media', destSubdir: 'Blue/Season 01' }]
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409, data: { destinations } } })
  await preview()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  const pick = await screen.findByLabelText(/já baixa para mais de uma pasta/)
  fireEvent.change(pick, { target: { value: '0' } })
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 403, data: { error: 'download destination not permitted' } } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findAllByText('Destino recusado. Escolha outra pasta.')
  const alternative = screen.getByRole('option', { name: '/media/Blue/Season 01' }).closest('select')!
  fireEvent.change(alternative, { target: { value: '0' } })
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 503, data: { error: 'download destination could not be checked' } } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findAllByText(/Não foi possível verificar o destino/)
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findByText(/Na fila 3/)
  for (const [body] of m.enqueue.mock.calls.slice(3)) {
    expect(body).toMatchObject({ onlyNew: true, destChosen: true, destBase: '/media', destSubdir: 'Blue/Season 01' })
  }
})

it('preserves another torrent’s explicit folder when only one destination is rejected', async () => {
  const destinations = [{ destBase: '/media', destSubdir: 'x' }, { destBase: '/media', destSubdir: 'Blue/Season 02' }]
  const conflict = { isAxiosError: true, response: { status: 409, data: { destinations } } }
  m.enqueue.mockRejectedValueOnce(conflict).mockRejectedValueOnce(conflict)
  await preview()
  fireEvent.click(screen.getByText('Confirmar downloads'))
  const picks = await screen.findAllByLabelText(/já baixa para mais de uma pasta/)
  expect(picks).toHaveLength(2)
  for (const pick of picks) fireEvent.change(pick, { target: { value: '0' } })
  m.enqueue.mockRejectedValueOnce({ isAxiosError: true, response: { status: 503 } })
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 403, data: { error: 'download destination not permitted' } } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findByText('Destino recusado. Escolha outra pasta.')
  const [kept, alternative] = screen.getAllByLabelText(/já baixa para mais de uma pasta/)
  expect(kept).toHaveValue('0')
  expect(alternative).toHaveValue('-1')
  expect(alternative).toHaveTextContent('/media/Blue/Season 02')
  fireEvent.change(alternative, { target: { value: '0' } })
  fireEvent.click(screen.getByText('Tentar novamente'))
  await screen.findByText(/Na fila 3/)
  expect(m.enqueue.mock.calls[4][0]).toMatchObject({ infoHash: 'a', destChosen: true, destSubdir: 'x' })
  expect(m.enqueue.mock.calls[5][0]).toMatchObject({ infoHash: 'b', destChosen: true, destSubdir: 'Blue/Season 02' })
})

it('uploads to Drive, without queue options, and leaves cancelled uploads unticked', async () => {
  const [a, b] = ['a'.repeat(40), 'b'.repeat(40)]
  m.find.mockResolvedValue({ failedSearches: 0, failedMetadata: 0, choices: [
    { episode: episodes[0], sources: [source(a, 1)] }, { episode: episodes[1], sources: [source(b, 2)] },
  ] })
  m.drives.mockResolvedValue([{ accountId: 'conta', logicalId: 'series' }])
  m.pubs.mockResolvedValue([{ assetId: `torrent:${b}:2`, state: 'failed' }])
  m.batch.mockResolvedValue({ id: 'j', status: 'finished', total: 1, done: 1, created: 0, existing: 0, skipped: 0, failed: 1,
    files: [{ index: 1, status: 'failed', error: 'invalid publication request' }] })
  await preview()
  expect(screen.getByText(/cancelado ou com falha antes/)).toBeTruthy()
  expect(screen.getByText('1 de 2 selecionados')).toBeTruthy()
  const option = await screen.findByRole<HTMLOptionElement>('option', { name: /series/ })
  fireEvent.change(option.closest('select')!, { target: { value: option.value } })
  await screen.findByText(/não há prioridade nem início pausado/)
  expect(screen.getByLabelText('Prioridade').closest('fieldset')?.disabled).toBe(true)
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Falhas 1/)
  expect(m.batch.mock.calls[0][0]).toMatchObject({ infoHash: a, fileIndices: [1], accountId: 'conta', logicalId: 'series', subdir: 'Blue/Season 01' })
  expect(m.enqueue).not.toHaveBeenCalled()
  expect(screen.getAllByRole('alert').length).toBeGreaterThan(0)
  fireEvent.click(screen.getByText('Voltar'))
})

it('offers the seasons and keeps the whole-show search by default', async () => {
  page()
  const select = await screen.findByLabelText<HTMLSelectElement>('Temporada')
  expect(select.value).toBe('')
  expect([...select.options].map(o => o.textContent)).toEqual(['Todas as temporadas', 'Temporada 1 · 3 ep.', 'Temporada 2 · 1 ep.'])
  expect(screen.getByText(/Busque fontes para todas as temporadas/)).toBeTruthy()
  fireEvent.click(screen.getByText('Baixar todos'))
  await screen.findByText('Revisar downloads')
  expect(m.find.mock.calls[0][0]).toEqual({ id: 7, title: 'Blue', episodes })
  expect(m.find.mock.calls[0][3]).toBeUndefined()
  fireEvent.click(screen.getByText('Voltar'))
  expect(screen.getByLabelText('Temporada')).toHaveValue('')
})

it('narrows the search and the preview to the chosen season, and files it under that season', async () => {
  page()
  fireEvent.change(await screen.findByLabelText('Temporada'), { target: { value: '2' } })
  expect(m.find).not.toHaveBeenCalled()
  expect(screen.getByText(/Busque fontes para a temporada 2/)).toBeTruthy()
  expect(screen.queryByText('Baixar todos')).toBeNull()
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  await screen.findByText('Revisar downloads')
  expect(m.find.mock.calls[0][0]).toMatchObject({ id: 7, title: 'Blue', episodes })
  expect(m.find.mock.calls[0][3]).toBe(2)
  expect(screen.queryByText(/Temporada 1/)).toBeNull()
  expect(screen.getByText('1 de 1 selecionados')).toBeTruthy()
  fireEvent.change((await screen.findByRole('option', { name: 'Mídia' })).closest('select')!, { target: { value: '/media' } })
  await screen.findByText(/Blue\/Season 02/)
  fireEvent.click(screen.getByText('Desmarcar todos'))
  expect(screen.getByText(/Blue\/Season 02/)).toBeVisible()
  fireEvent.click(screen.getByText('Marcar todos'))
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Na fila 1/)
  expect(m.enqueue).toHaveBeenCalledTimes(1)
  expect(m.enqueue.mock.calls[0][0]).toMatchObject({ infoHash: 'b', destBase: '/media', destSubdir: 'Blue/Season 02', files: [{ fileIndex: 4 }] })
})

it('offers no season choice for a show with a single season', async () => {
  m.catalog.mockResolvedValue({ id: 7, title: 'Blue', episodes: episodes.filter(e => e.season === 1) })
  page()
  await screen.findByText('Baixar todos')
  expect(screen.queryByLabelText('Temporada')).toBeNull()
  expect(screen.getByText(/Busque fontes para todas as temporadas/)).toBeTruthy()
})

it('keeps the chosen season through a failed search', async () => {
  m.find.mockRejectedValueOnce(new Error('No search answered'))
  page()
  fireEvent.change(await screen.findByLabelText('Temporada'), { target: { value: '2' } })
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  expect((await screen.findByRole('alert')).textContent).toContain('Falha ao consultar fontes')
  expect(screen.getByLabelText('Temporada')).toHaveValue('2')
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  await screen.findByText('Revisar downloads')
  expect(m.find.mock.calls.map(c => c[3])).toEqual([2, 2])
})

it('keeps the new season preview when the cancelled search finishes last', async () => {
  const season1 = deferred<typeof choices>()
  const season2 = deferred<typeof choices>()
  m.find.mockImplementation(async (_c, _signal, _progress, season) => ({
    choices: await (season === 1 ? season1 : season2).promise, failedSearches: 0, failedMetadata: 0,
  }))
  page()
  fireEvent.change(await screen.findByLabelText('Temporada'), { target: { value: '2' } })
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  const select = screen.getByLabelText<HTMLSelectElement>('Temporada')
  expect(select).toBeDisabled()
  expect(select).toHaveValue('2')
  expect(m.find.mock.calls[0][3]).toBe(2)
  fireEvent.click(await screen.findByText('Cancelar'))
  expect(m.find.mock.calls[0][1].aborted).toBe(true)
  expect(select).toBeEnabled()
  expect(select).toHaveValue('2')
  fireEvent.change(select, { target: { value: '' } })
  expect(screen.getByText('Baixar todos')).toBeTruthy()
  fireEvent.change(select, { target: { value: '1' } })
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  await act(async () => season1.resolve(choices.slice(0, 3)))
  await screen.findByText('Revisar downloads')
  await act(async () => season2.resolve(choices.slice(3)))
  expect(screen.getByText('Temporada 1 · 3 ep.')).toBeVisible()
  expect(screen.queryByText(/Temporada 2/)).toBeNull()
  expect(m.enqueue).not.toHaveBeenCalled()
})

it('shows a season without sources as such, without the other seasons', async () => {
  m.find.mockResolvedValue({ choices: [{ episode: episodes[3], sources: [] }], failedSearches: 0, failedMetadata: 0 })
  page()
  fireEvent.change(await screen.findByLabelText('Temporada'), { target: { value: '2' } })
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  await screen.findByText('Revisar downloads')
  expect(screen.getAllByText('Sem fonte identificada')).toHaveLength(1)
  expect(screen.getByText('Episódios sem fonte disponível · 1. Apenas os selecionados entrarão na fila.')).toBeTruthy()
  expect(screen.getByText('0 de 1 selecionados')).toBeTruthy()
  expect(screen.queryByText('Confirmar downloads')).toBeNull()
})

it('sends a chosen season to Drive under that season', async () => {
  m.drives.mockResolvedValue([{ accountId: 'conta', logicalId: 'series' }])
  m.batch.mockResolvedValue({ id: 'j', status: 'finished', total: 1, done: 1, created: 1, existing: 0, skipped: 0, failed: 0, files: [] })
  page()
  fireEvent.change(await screen.findByLabelText('Temporada'), { target: { value: '2' } })
  fireEvent.click(screen.getByText('Pesquisar fontes'))
  await screen.findByText('Revisar downloads')
  expect(screen.queryByText(/Temporada 1/)).toBeNull()
  const option = await screen.findByRole<HTMLOptionElement>('option', { name: /series/ })
  fireEvent.change(option.closest('select')!, { target: { value: option.value } })
  fireEvent.click(screen.getByText('Confirmar downloads'))
  await screen.findByText(/Na fila 1/)
  expect(m.batch.mock.calls[0][0]).toMatchObject({ infoHash: 'b', fileIndices: [4], accountId: 'conta', logicalId: 'series', subdir: 'Blue/Season 02' })
  expect(m.enqueue).not.toHaveBeenCalled()
})
