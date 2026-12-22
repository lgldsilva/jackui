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
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList:()=> <p>File actions</p>}))
vi.mock('../../downloadInspect/PeersTab',()=>({default:()=> <p>Peer list</p>}))
vi.mock('../../../api/stream-health',()=>({streamTrackers:vi.fn(async()=>[])}))
vi.mock('../NetworkTab',()=>({NetworkTab:()=> <p>Limits</p>}))

const hash = 'f'.repeat(40)
const showHash = 'd'.repeat(40)
// Dois episódios do mesmo torrent, sem enxame ao vivo: a linha mostra a pasta
// comum ('Season'), nunca o nome de um episódio (paridade com o E2E dm-files).
const episodes = [25, 75].map((percent, fileIndex) => ({
  name:`Episode ${fileIndex + 1}.mkv`, infoHash:showHash, id:fileIndex + 1, fileIndex,
  filePath:`Season/Episode ${fileIndex + 1}.mkv`, fileSize:1000, status:'completed',
  bytesDownloaded:percent * 10, progress:percent / 100, downRate:0,
})) as DownloadEntry[]
// fileIndex >= 0 torna a linha file-scoped no modelo achatado do painel; aqui
// a tabela agrupada exibe o torrent, com o nome armazenado (arquivo único).
const fileEntry = {
  name:'Movie',infoHash:hash,id:4,fileIndex:0,filePath:'/data/Movie.mkv',status:'downloading',
  magnet:'magnet:?tr=https://amigos-share.club/key',bytesDownloaded:345,fileSize:1000,downRate:100,eta:8,
} as DownloadEntry
const doneEntry = {
  name:'Done',infoHash:'b'.repeat(40),id:5,fileIndex:0,filePath:'/data/Done.mkv',status:'completed',
  magnet:'magnet:?tr=https://amigos-share.club/key',bytesDownloaded:1000,fileSize:1000,downRate:0,
} as DownloadEntry
// Filho SEM name: a busca deve casar pelo filePath sem quebrar.
const unnamedEntry = {
  infoHash:'e'.repeat(40),id:9,filePath:'/data/NoName/clip.mkv',fileSize:10,
  status:'downloading',bytesDownloaded:1,downRate:0,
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
  tabDownloads:{all:[...episodes,fileEntry,doneEntry,unnamedEntry],completed:[...episodes,doneEntry],network:[],paused:[],queued:[],failed:[]},
  tabTorrents:{all:[streamTorrent],completed:[streamTorrent],network:[],paused:[],queued:[],failed:[]},
  drive:scope.drive,totalDown:10,totalUp:4,totalPeers:0,activeTab:'all',
  onSetPriority:mocks.priority,onTorrentPriority:mocks.priority,
  openLocalFor:()=>undefined,
} as unknown as Content
function props(){
  return {content,scope,add:vi.fn(),classic:vi.fn(),change:vi.fn(),tab:vi.fn(),refresh:vi.fn(),
    guest:false,admin:true,domain:''}
}

beforeEach(async()=>{
  await i18n.changeLanguage('pt')
  localStorage.clear()
  // Preferência antiga filesView=true (lista de arquivos) deve ser ignorada.
  localStorage.setItem('jackui:downloads.filesView','true')
  mocks.get.mockResolvedValue({data:{listen:321,vpn:'mismatch',forwarded:654}})
  mocks.confirm.mockResolvedValue(true)
})
afterEach(()=>{ cleanup();vi.resetAllMocks() })

function at(selector:string) {
  const el = document.querySelector<HTMLElement>(selector)
  if (!el) throw Error(selector)
  return el
}
const groupedNames = () => [...document.querySelectorAll('.dm-row .dm-name')].map(el => el.textContent)
const asideButton = (label:string) => [...document.querySelectorAll('aside button')]
  .find(b => b.textContent?.includes(label)) as HTMLElement

it('ignores the persisted files preference and always renders the grouped queue without mixing origins',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText('Season') // pasta comum, não 'Episode 1.mkv'
  expect(at('.dm-head')).not.toBeNull()                 // tabela agrupada
  expect(document.querySelector('.dm-pager')).toBeNull() // paginação da lista flat saiu do topo
  // Sem misturar origens: locais primeiro, depois stream, depois Drive.
  expect(groupedNames()).toEqual(['Season','Movie','Done','/data/NoName/clip.mkv','Stream','Folder'])
})

it('finds a torrent by known child names even when the row shows the folder',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText('Season')
  fireEvent.change(at('input[type=search]'),{target:{value:'Episode 2.mkv'}}) // nome do FILHO, não da linha ('Season')
  expect(at('.dm-row .dm-name')).toHaveTextContent('Season')
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  fireEvent.change(at('input[type=search]'),{target:{value:showHash}}) // hash também casa
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  fireEvent.change(at('input[type=search]'),{target:{value:'clip.mkv'}}) // filho sem name: casa pelo filePath
  expect(document.querySelectorAll('.dm-row')).toHaveLength(1)
  fireEvent.change(at('input[type=search]'),{target:{value:'zzz'}})
  expect(screen.getByText(i18n.t('manager.empty'))).toBeVisible()
})

it('filters grouped rows by state from the sidebar',async()=>{
  render(<Manager {...props()}/>)
  await screen.findByText('Season')
  fireEvent.click(asideButton(i18n.t('manager.downloading')))
  const names = groupedNames()
  expect(names).toContain('Movie')           // local baixando
  expect(names).toContain('Stream')          // stream baixando
  expect(names).toContain('Folder')          // pack publicando (uploading)
  expect(names).not.toContain('Season')      // episódios concluídos
  expect(names).not.toContain('Done')        // concluído
})

it('shows the active-tab chip and returns to the all tab when a filter is picked',async()=>{
  const p = props()
  render(<Manager {...p} content={{...content,activeTab:'completed'}}/>)
  await screen.findByText('Done')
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
  expect(document.querySelector('.dm-row')).toBeNull()
})

it('does not offer priority to guests',async()=>{
  const original = HTMLDialogElement.prototype.showModal
  HTMLDialogElement.prototype.showModal = vi.fn()
  try {
    render(<Manager {...props()} guest admin={false}/>)
    await screen.findByText('Season')
    fireEvent.contextMenu(at('.dm-row .dm-hit'))
    expect(at('.dm-menu')).not.toBeNull()          // menu abre
    expect(document.querySelector('[data-submenu=priority]')).toBeNull() // sem prioridade
  } finally { HTMLDialogElement.prototype.showModal=original }
})
