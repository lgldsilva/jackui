import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

const mocks = vi.hoisted(() => ({
  confirm:vi.fn(), pause:vi.fn(), port:vi.fn(), seed:vi.fn(), priority:vi.fn(), stream:vi.fn(),
}))
vi.mock('../../../api/http',()=>({api:{get:mocks.port}}))
vi.mock('../../../api/client',()=>({downloadBatchPause:mocks.pause,streamPause:mocks.stream}))
vi.mock('../../../api/publication',()=>({setPackSeed:mocks.seed}))
vi.mock('../../ConfirmDialog',()=>({useConfirm:()=>mocks.confirm}))
vi.mock('../../publication/PublicationContext',()=>({
  usePublication:()=>({destinations:[{accountId:'a',logicalId:'b',seedable:true,seedNode:'Seed1'}]}),
}))
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList:()=> <p>File actions</p>}))
vi.mock('./tree/FileTree', () => ({ FileTree:({rows}:{rows?:readonly unknown[]}) => <p>{rows?.length ?? 0} file rows</p>}))
vi.mock('./FilesActions',()=>({FilesActions:({rows}:{rows?:readonly unknown[]}) => rows?.length ? <p>{rows.length} chosen</p> : null}))
vi.mock('../../downloadInspect/PeersTab',()=>({default:()=> <p>Peer list</p>}))
vi.mock('../../../api/stream-health',()=>({streamTrackers:vi.fn(async()=>[])}))
vi.mock('../NetworkTab',()=>({NetworkTab:()=> <p>Limits</p>}))

const infoHash = 'f'.repeat(40)
const file = {
  name:'Movie',infoHash,id:4,status:'downloading',magnet:'magnet:?tr=https://amigos-share.club/key',
  bytesDownloaded:345,fileSize:1000,downRate:100,eta:8,
} as DownloadEntry
const torrent = {
  infoHash,name:'Stream',status:'downloading',progress:0.6,bytesDownloaded:30,bytesUploaded:10,
  activePeers:4,seeders:2,trackers:['https://test.test/secret'],downRate:10,upRate:4,totalSize:200,
} as TorrentInfo
const pack = {
  infoHash,folder:'Folder',total:3,running:1,waiting:1,totalBytes:100,verifiedBytes:30,rateBps:5,
  seedRequested:1,seeding:1,archived:0,nodes:['Drive1'],accountId:'a',logicalId:'b',
  cancelled:0,failed:0,verified:1,createdAt:'',updatedAt:'',
} satisfies PublicationPack
const scope = trackerScope([file],[torrent],{items:[],packs:[pack],reload:vi.fn()},'')
const content = {
  tabDownloads:{all:[file]},tabTorrents:{all:[{...torrent,infoHash:'other'}]},
  drive:scope.drive,totalDown:10,totalUp:4,activeTab:'all',onSetPriority:mocks.priority,onTorrentPriority:mocks.priority,
  openLocalFor:()=>undefined,
} as unknown as Content
function props(){
  return {content,scope,add:vi.fn(),classic:vi.fn(),change:vi.fn(),tab:vi.fn(),refresh:vi.fn(),
    guest:false,admin:true,domain:''}
}

beforeEach(async()=>{
  HTMLDialogElement.prototype.showModal=function(){ this.open=true } // jsdom has none
  await i18n.changeLanguage('pt')
  localStorage.clear()
  // Preferência antiga da lista de arquivos deve ser IGNORADA: a tabela é
  // sempre a fila agrupada.
  localStorage.setItem('jackui:downloads.filesView', 'true')
  mocks.port.mockResolvedValue({data:{listen:321,vpn:'mismatch',forwarded:654}})
  mocks.confirm.mockResolvedValue(true)
})
afterEach(()=>{ cleanup();vi.resetAllMocks() })

function at(selector:string) {
  const el = document.querySelector<HTMLElement>(selector)
  if (!el) throw Error(selector)
  return el
}
const click = (selector:string) => fireEvent.click(at(selector))

it('always shows the grouped queue, opens files by default and keeps the last tab across parents',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText(/VPN divergente/)
  // Tabela agrupada mesmo com filesView=true persistido; live.name vence o nome do arquivo.
  expect(document.querySelector('.dm-head')).not.toBeNull()
  expect(document.querySelector('.dm-pager')).toBeNull()
  expect(at('.dm-row .dm-name')).toHaveTextContent('Stream') // live.name, não 'Movie'
  click('.dm-row .dm-hit')
  expect(at('.dm-tabs button:nth-child(4)')).toHaveAttribute('aria-pressed','true') // aba files por padrão
  expect(at('.dm-detail-body')).toHaveTextContent('1 file rows') // lista compacta do PAI
  click('.dm-tabs button:nth-child(2)')
  expect(screen.getByText('Peer list')).toBeVisible()
  click('.dm-tabs button:nth-child(3)')
  await screen.findByText('test.test') // TrackerTab scrapes async, then falls back to the masked announce hosts
  expect(at('.dm-detail')).toHaveTextContent('test.test')
  expect(at('.dm-detail')).not.toHaveTextContent('secret')
  click('.dm-tabs button:nth-child(2)')
  click('.dm-row:last-child .dm-hit') // troca de pai mantém a última aba selecionada
  expect(screen.queryByText('Peer list')).toBeNull() // pack sem enxame conhecido
  expect(at('.dm-tabs button:nth-child(2)')).toHaveAttribute('aria-pressed','true')
  click('.dm-tabs button:nth-child(1)')
  expect(at('.dm-summary')).toHaveTextContent('Drive1')
  expect(at('.dm-summary')).toHaveTextContent('Seed1')
  click('.dm-tabs button:nth-child(4)') // pack: ações legadas do painel
  expect(screen.getByText('File actions')).toBeVisible()
  click('.dm-tabs button:last-child')
  expect(document.querySelector('.dm-detail')).toBeNull()
})

it('scopes batch operations to the visible selection, warns before pause, and reports failures',async()=>{
  const p=props()
  render(<Manager {...p}/>)
  fireEvent.change(at('input[type=search]'),{target:{value:'Mov'}}) // nome do FILHO, não da linha ('Stream')
  click('.dm-head input')
  mocks.confirm.mockResolvedValueOnce(false)
  click('[aria-label="Pausar"]')
  expect(mocks.confirm.mock.calls[0][0].message).toContain('72 h')
  expect(mocks.pause).not.toHaveBeenCalled()
  mocks.pause.mockRejectedValueOnce(Error('offline'))
  click('[aria-label="Pausar"]')
  await waitFor(()=>expect(p.refresh).toHaveBeenCalled())
  expect(mocks.pause).toHaveBeenCalledWith([4])
  expect(mocks.seed).not.toHaveBeenCalled()
  click('[role=status] button')
  fireEvent.change(at('input[type=search]'),{target:{value:''}})
  click('.dm-row:last-child input')
  click('[aria-label="Semear"]')
  await waitFor(()=>expect(mocks.seed).toHaveBeenCalledWith(pack,true))
})

it('sorts, hides and restores columns, filters server and tracker, toggles rows and clears stale selections',async()=>{
  const p=props()
  const ui=render(<Manager {...p}/>)
  await screen.findByText(/VPN divergente/)
  click('.dm-head .dm-name button')
  expect(at('.dm-row .dm-name')).toHaveTextContent('Folder')
  click('.dm-head .dm-name button')
  expect(at('.dm-row .dm-name')).toHaveTextContent('Stream')
  click('.dm-head .dm-progress button')
  click('.dm-head .dm-columns')
  const status=()=>fireEvent.click(screen.getByRole('menuitemcheckbox',{name:'Estado'}))
  status()
  expect(document.querySelector('.dm-row .dm-state')).toBeNull()
  status()
  fireEvent.click(screen.getByRole('menuitem',{name:'Restaurar colunas'}))
  click('.dm-row input')
  click('.dm-row input')
  click('.dm-head input')
  click('.dm-head input')
  click('.dm-toggle')
  fireEvent.click(screen.getByRole('button',{name:/^test\.test/}))
  expect(document.querySelectorAll('.dm-row')).toHaveLength(2)
  click('.dm-clear')
  fireEvent.change(at('aside select'),{target:{value:'Drive1'}})
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  click('.dm-clear')
  click('.dm-row input')
  ui.rerender(<Manager {...p} content={{...content,tabDownloads:{...content.tabDownloads,all:[]}}}/>)
  expect(at('.dm-head input')).not.toBeChecked()
  click('.dm-new')
  fireEvent.click(document.querySelector('.dm-classic')!) // header button switches to the card view
  expect(p.add).toHaveBeenCalled()
  expect(p.classic).toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button',{name:i18n.t('manager.limits')}))
  expect(p.tab).toHaveBeenCalledWith('network')
  click('button.dm-down')
  expect(p.tab).toHaveBeenCalledTimes(2)
  expect(p.tab).toHaveBeenLastCalledWith('network')
})

it('does not expose admin probes or selection commands to guests',()=>{
  render(<Manager {...props()} admin={false} guest/>)
  expect(mocks.port.mock.calls.map(c => c[0])).toEqual(['/downloads/node-status'])
  expect(at('.dm-row input')).toBeDisabled()
  expect(document.querySelector('.dm-new')).toBeNull()
  expect(document.querySelector('[aria-label=Pausar]')).toBeNull()
})

it('allows priority changes from the context menu only on active transfers',async()=>{
  const original = HTMLDialogElement.prototype.showModal
  HTMLDialogElement.prototype.showModal = vi.fn()
  try {
    render(<Manager {...props()}/>)
    await screen.findByText(/VPN divergente/)
    fireEvent.contextMenu(at('.dm-row .dm-hit'))
    click('[data-submenu=priority]')
    click('.dm-submenu button')
    expect(mocks.priority).toHaveBeenCalledWith(4,'low')
    fireEvent.contextMenu(at('.dm-row:nth-child(3) .dm-hit'))
    click('[data-submenu=priority]')
    click('.dm-submenu button')
    expect(mocks.priority).toHaveBeenCalledWith('other','low')
    fireEvent.contextMenu(at('.dm-row:last-child .dm-hit'))
    expect(document.querySelector('[data-submenu=priority]')).toBeNull()
    click('.dm-menu > button')
    expect(at('.dm-summary')).toHaveTextContent('Drive1')
  } finally { HTMLDialogElement.prototype.showModal=original }
})

it('keeps details available when telemetry, metadata and node information are missing', async()=>{
  mocks.port.mockRejectedValueOnce(Error('offline'))
  const pending = { ...pack,accountId:'other',infoHash:'',nodes:[],seeding:0,trackerDomains:[],totalBytes:0 }
  const partial = trackerScope([],[],{items:[],packs:[pending],reload:vi.fn()},'')
  render(<Manager {...props()} scope={partial}/>)
  await screen.findByText(/VPN desconhecida/)
  click('.dm-row:last-child .dm-hit')
  click('.dm-tabs button:nth-child(1)') // clique abre files; resumo vem da aba
  expect(at('.dm-summary')).toHaveTextContent('Drive · —')
  click('.dm-tabs button:nth-child(2)')
  expect(at('.dm-detail-body')).toHaveTextContent(i18n.t('downloads.page.swarmUnknown'))
  click('.dm-tabs button:nth-child(3)')
  expect(at('.dm-detail-body')).toHaveTextContent('—')
  click('.dm-tabs button:nth-child(4)')
  expect(screen.getByText('File actions')).toBeVisible()
  click('.dm-row:nth-child(3) .dm-hit') // troca de pai mantém a última aba (files)
  expect(at('.dm-tabs button:nth-child(4)')).toHaveAttribute('aria-pressed','true')
  // O hook do painel expande o pai de stream pelo enxame conhecido do fixture
  // (tabTorrents): a garantia do Manager é pai + lista compacta, sem erro.
  expect(at('.dm-detail-body')).toHaveTextContent('Stream')
  expect(at('.dm-detail-body')).toHaveTextContent('1 file rows')
  click('.dm-tabs button:nth-child(1)')
  expect(at('.dm-summary')).toHaveTextContent('Streaming')
  click('.dm-head .dm-ratio button')
})

it('explains that pausing the pack stops seed only, and cancel sends no command',async()=>{
  mocks.confirm.mockResolvedValueOnce(false)
  render(<Manager {...props()}/>)
  await screen.findByText(/VPN divergente/)
  click('.dm-row:last-child input')
  click('[aria-label="Pausar"]')
  expect(mocks.confirm.mock.calls[0][0].message).toContain(i18n.t('manager.pauseDrive'))
  expect(mocks.seed).not.toHaveBeenCalled()
})

it('constrains column drags and persists their width',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText(/VPN divergente/)
  const handle = at('.dm-size .dm-handle')
  handle.setPointerCapture=vi.fn()
  fireEvent.pointerDown(handle,{pointerId:1,clientX:5})
  handle.onpointermove?.(new PointerEvent('pointermove',{clientX:1000}))
  handle.onlostpointercapture?.(new PointerEvent('lostpointercapture'))
  await waitFor(()=>expect(at('.dm-grid').style.gridTemplateColumns).toContain('580px'))
})

const searchQueue = (value: string) => fireEvent.change(at('input[type=search]'), { target: { value } })
const episodes = [{ index: 0, path: 'Season/Space.mkv', size: 100, downloaded: 10, progress: 0.1 }] as TorrentInfo['files']

it('finds a stream by known files and keeps its panel only while the stream matches', async () => {
  const streams = [{ ...torrent, infoHash: 'other', files: episodes }]
  render(<Manager {...props()} content={{ ...content, tabTorrents: { ...content.tabTorrents, all: streams } }}/>)
  await screen.findByText(/VPN divergente/)
  searchQueue('Space.mkv')
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  click('.dm-row .dm-hit')
  searchQueue('Season')
  expect(at('.dm-detail')).toHaveTextContent('1 file rows')
  searchQueue('unrelated')
  expect(document.querySelector('.dm-detail')).toBeNull()
  searchQueue('')
  expect(document.querySelector('.dm-detail')).toBeNull()
})

it('remembers files loaded by the panel until the whole torrent leaves the queue', async () => {
  const whole = { ...file, fileIndex: -2 }
  mocks.port.mockImplementation(async (path: string) => ({
    data: path.endsWith('/details') ? { download: whole, torrent: { ...torrent, files: [...episodes!, { ...episodes![0], index: 1, path: 'Extra.mkv' }] } }
      : { listen: 321, vpn: 'mismatch', forwarded: 654 },
  }))
  const queueWith = (all: DownloadEntry[]) => ({ ...content, tabDownloads: { ...content.tabDownloads, all } })
  const view = render(<Manager {...props()} content={queueWith([whole])}/>)
  await screen.findByText(/VPN divergente/)
  click('.dm-row .dm-hit')
  await screen.findByText('2 file rows')
  searchQueue('Space.mkv')
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  click('.dm-tabs button:last-child')
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  view.rerender(<Manager {...props()} content={queueWith([])}/>)
  view.rerender(<Manager {...props()} content={queueWith([whole])}/>)
  expect(document.querySelectorAll('.dm-row')).toHaveLength(0)
})

it('does not match unselected siblings in live metadata', async () => {
  const liveScope = trackerScope([file], [{ ...torrent, files: episodes }], scope.drive, '')
  render(<Manager {...props()} scope={liveScope}/>)
  await screen.findByText(/VPN divergente/)
  click('.dm-row .dm-hit')
  searchQueue('Space.mkv')
  expect(document.querySelectorAll('.dm-row')).toHaveLength(0)
})
