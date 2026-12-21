import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

const mocks = vi.hoisted(() => ({
  get:vi.fn(), confirm:vi.fn(), pause:vi.fn(), priority:vi.fn(), stream:vi.fn(), seed:vi.fn(),
}))
vi.mock('../../../api/http',()=>({api:{get:mocks.get}}))
vi.mock('../../../api/client',()=>({downloadBatchPause:mocks.pause,streamPause:mocks.stream}))
vi.mock('../../../api/publication',()=>({setPackSeed:mocks.seed}))
vi.mock('../../ConfirmDialog',()=>({useConfirm:()=>mocks.confirm}))
vi.mock('../../publication/PublicationContext',()=>({
  usePublication:()=>({destinations:[{accountId:'a',logicalId:'b',seedable:true,seedNode:'Seed1'}]}),
}))
vi.mock('../DownloadsTabContent',()=>({DownloadsTabContent:()=> <p>File actions</p>}))
vi.mock('../../downloadInspect/PeersTab',()=>({default:()=> <p>Peer list</p>}))
vi.mock('../../../api/stream-health',()=>({streamTrackers:vi.fn(async()=>[])}))
vi.mock('../NetworkTab',()=>({NetworkTab:()=> <p>Limits</p>}))

const hash = 'f'.repeat(40)
// fileIndex >= 0 torna a linha achatada file-scoped (parent 'file'), a única
// forma que recebe comando de prioridade na visão flat.
const fileEntry = {
  name:'Movie',infoHash:hash,id:4,fileIndex:0,filePath:'/data/Movie.mkv',status:'downloading',
  magnet:'magnet:?tr=https://amigos-share.club/key',bytesDownloaded:345,fileSize:1000,downRate:100,eta:8,
} as DownloadEntry
const doneEntry = {
  name:'Done',infoHash:'b'.repeat(40),id:5,fileIndex:0,filePath:'/data/Done.mkv',status:'completed',
  magnet:'magnet:?tr=https://amigos-share.club/key',bytesDownloaded:1000,fileSize:1000,downRate:0,
} as DownloadEntry
const streamTorrent = {
  infoHash:'a'.repeat(40),name:'Stream',status:'downloading',progress:0.6,bytesDownloaded:30,bytesUploaded:10,
  activePeers:4,seeders:2,trackers:['https://test.test/secret'],downRate:10,upRate:4,totalSize:200,
} as TorrentInfo
const pack = {
  infoHash:'c'.repeat(40),folder:'Folder',total:3,running:1,waiting:1,totalBytes:100,verifiedBytes:30,rateBps:5,
  seedRequested:1,seeding:1,archived:0,nodes:['Drive1'],accountId:'a',logicalId:'b',
  cancelled:0,failed:0,verified:1,createdAt:'',updatedAt:'',
} satisfies PublicationPack
const scope = trackerScope([fileEntry,doneEntry],[streamTorrent],{items:[],packs:[pack],reload:vi.fn()},'')
const content = {
  tabDownloads:{all:[fileEntry,doneEntry],completed:[doneEntry],network:[],paused:[],queued:[],failed:[]},
  tabTorrents:{all:[streamTorrent],completed:[streamTorrent],network:[],paused:[],queued:[],failed:[]},
  drive:scope.drive,totalDown:10,totalUp:4,totalPeers:0,activeTab:'all',
  onSetPriority:mocks.priority,onTorrentPriority:mocks.priority,
} as unknown as Content
function props(){
  return {content,scope,add:vi.fn(),classic:vi.fn(),change:vi.fn(),tab:vi.fn(),refresh:vi.fn(),
    guest:false,admin:true,domain:''}
}

beforeEach(async()=>{
  await i18n.changeLanguage('pt')
  localStorage.clear()
  // Sem 'jackui:downloads.filesView' o default é a visão FLAT de arquivos.
  mocks.get.mockResolvedValue({data:{listen:321,vpn:'mismatch',forwarded:654}}) // payload sem items → legacy
  mocks.confirm.mockResolvedValue(true)
})
afterEach(()=>{ cleanup();vi.resetAllMocks() })

function at(selector:string) {
  const el = document.querySelector<HTMLElement>(selector)
  if (!el) throw Error(selector)
  return el
}
const hit = (name:string) => screen.getByLabelText(`${i18n.t('manager.details')} ${name}`)
const flatNames = () => [...document.querySelectorAll('.dm-row .dm-name')].map(el => el.textContent)
const asideButton = (label:string) => [...document.querySelectorAll('aside button')]
  .find(b => b.textContent?.includes(label)) as HTMLElement

it('offers context-menu priority in the flat view only for active local files',async()=>{
  const original = HTMLDialogElement.prototype.showModal
  HTMLDialogElement.prototype.showModal = vi.fn()
  try {
    render(<Manager {...props()}/>)
    await screen.findByText('Movie.mkv')
    // Header da visão flat: alterna para torrents (aria-label de 'Torrents').
    expect(at('.dm-classic')).toHaveAttribute('aria-label','Torrents')
    // Arquivo local ativo e file-scoped: prioridade disponível.
    fireEvent.contextMenu(hit('Movie.mkv'))
    expect(at('.dm-menu div')).not.toBeNull()
    fireEvent.click(at('.dm-menu div button')) // Baixa
    expect(mocks.priority).toHaveBeenCalledWith(4,'low')
    // Arquivo concluído: nenhuma prioridade.
    fireEvent.contextMenu(hit('Done.mkv'))
    expect(document.querySelector('.dm-menu div')).toBeNull()
    // Linha de stream: nenhuma prioridade.
    fireEvent.contextMenu(hit('Stream'))
    expect(document.querySelector('.dm-menu div')).toBeNull()
    // Linha de Drive (pack com nós): nenhuma prioridade, mas o menu abre.
    fireEvent.contextMenu(hit('Folder'))
    expect(document.querySelector('.dm-menu div')).toBeNull()
    expect(at('.dm-menu button')).not.toBeNull()
  } finally { HTMLDialogElement.prototype.showModal=original }
})

it('filters flat rows by search and state, and flags the local legacy source',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText('Movie.mkv')
  expect(document.querySelector('.dm-source-note')).not.toBeNull() // endpoint indisponível → fila local
  fireEvent.change(at('input[type=search]'),{target:{value:'zzz'}})
  expect(screen.getByText(i18n.t('manager.empty'))).toBeVisible()
  fireEvent.change(at('input[type=search]'),{target:{value:''}})
  fireEvent.click(asideButton(i18n.t('manager.downloading')))
  const shown = flatNames().join('|')
  expect(shown).toContain('Movie')
  expect(shown).not.toContain('Done')
})

it('pages the API-backed flat view with explicit next/previous',async()=>{
  const page = { items:[{ id:'m1',kind:'local',downloadId:4,infoHash:hash,fileIndex:0,
    name:'movie.mkv',size:1000,downloaded:400,progress:0.4,status:'downloading' }], total:60, nextCursor:'c2' }
  mocks.get.mockImplementation((url:string,config?:{params?:{cursor?:string}})=>{
    if (url.includes('manager/files')) return Promise.resolve({ data: config?.params?.cursor
      ? { items:[], total:60 } : page })
    return Promise.resolve({ data:{ listen:321,vpn:'mismatch',forwarded:654 } })
  })
  render(<Manager {...props()}/>)
  await screen.findByText('movie.mkv')
  const pager = at('.dm-pager')
  const buttons = [...pager.querySelectorAll('button')]
  expect(buttons[0]).toBeDisabled() // página 0
  expect(buttons[1]).toBeEnabled()  // nextCursor presente
  fireEvent.click(buttons[1])
  await vi.waitFor(()=>expect(mocks.get.mock.calls.some(call => {
    const [u, cfg] = call as [string, { params?: { cursor?: string } } | undefined]
    return String(u).includes('manager/files') && cfg?.params?.cursor === 'c2'
  })).toBe(true))
  await screen.findByText(i18n.t('manager.empty'))
  expect([...at('.dm-pager').querySelectorAll('button')][1]).toBeDisabled() // sem nextCursor
  expect([...at('.dm-pager').querySelectorAll('button')][0]).toBeEnabled()
})

it('shows the active-tab chip and returns to the all tab when a filter is picked',async()=>{
  const p = props()
  render(<Manager {...p} content={{...content,activeTab:'completed'}}/>)
  await screen.findByText('Done.mkv')
  expect(at('.dm-clear')).toHaveTextContent(i18n.t('manager.completed'))
  fireEvent.click(asideButton(i18n.t('manager.downloading')))
  expect(p.tab).toHaveBeenCalledWith('all')
})

it('replaces the table with the network panel on the network tab',()=>{
  render(<Manager {...props()} content={{...content,activeTab:'network'}}/>)
  expect(screen.getByText('Limits')).toBeVisible()
  expect(document.querySelector('.dm-bar')).toBeNull()
})

it('shows the loading placeholder while the content loads',()=>{
  render(<Manager {...props()} content={{...content,loading:true}}/>)
  expect(screen.getByText(i18n.t('manager.loading'))).toBeVisible()
})

it('does not offer priority to guests even in the flat view',async()=>{
  const original = HTMLDialogElement.prototype.showModal
  HTMLDialogElement.prototype.showModal = vi.fn()
  try {
    render(<Manager {...props()} guest admin={false}/>)
    await screen.findByText('Movie.mkv')
    fireEvent.contextMenu(hit('Movie.mkv'))
    expect(at('.dm-menu')).not.toBeNull()          // menu abre
    expect(document.querySelector('.dm-menu div')).toBeNull() // sem prioridade
  } finally { HTMLDialogElement.prototype.showModal=original }
})
