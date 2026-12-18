import { expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import { queue, subset, type Content } from './queue'
import { planJobs } from './Actions'

const infoHash = 'b'.repeat(40)
const dest = { accountId:'1', logicalId:'movies', seedNode:'seed', seedable:true }
const pack = {
  ...dest, infoHash, total:3, verified:3, verifiedBytes:400, totalBytes:400, running:0,
  waiting:0, seeding:3, seedRequested:3, cancelled:0, failed:0, createdAt:'', updatedAt:'', archived:0, folder:'A', nodes:['publisher'],
  trackerDomains:['tr.amigos-share.club'],
} satisfies PublicationPack
const pub = {
  ...dest, assetId:'torrent:'+infoHash+':1', name:'B', sourceMode:'swarm', state:'remote_verified',
  createdAt:'', updatedAt:'', nodeId:'publisher', id:'p', contentSize:100,
} satisfies Publication
const torrent = { infoHash, bytesDownloaded:150, bytesUploaded:75, status:'seeding' } as TorrentInfo
const file = { infoHash, id:5, fileSize:100, bytesDownloaded:100, name:'C', status:'completed' } as DownloadEntry
const drive = { items:[pub], packs:[pack], reload:async()=>{} }
const scope = trackerScope([file],[torrent],drive,'')
const content = {activeTab:'all',tabDownloads:{all:[file]},tabTorrents:{all:[]}} as unknown as Content

it('does not pause the local swarm when selecting just the Drive pack with the same hash', () => {
  const rows = queue(content,scope,[dest])
  expect(rows).toHaveLength(3)
  const selected = rows.filter(r=>r.pack)
  expect(selected[0]).toMatchObject({ ratio:0.5,state:'seeding',seedNode:'seed',risk:true,nodes:['publisher'] })
  expect(subset(scope,selected)).toMatchObject({items:[],torrents:[],drive:{items:[],packs:[pack]}})
  expect(planJobs(selected,scope,[dest],'pause')).toHaveLength(1)
  expect(planJobs(selected,scope,[dest],'resume')).toHaveLength(0)
  expect(planJobs(selected,scope,[],'seed')).toHaveLength(0)
  expect(planJobs([],scope,[dest],'pause')).toHaveLength(0)
})

it('scopes file, individual publication and standalone stream jobs independently', () => {
  const [local, , single] = queue(content,scope,[dest])
  expect(local).toMatchObject({ state:'seeding',progress:100 })
  expect(single).toMatchObject({ state:'completed',progress:100 })
  expect(planJobs([single],scope,[dest],'seed')).toHaveLength(1)
  expect(planJobs([single],scope,[dest],'pause')).toHaveLength(0)
  const [stream] = queue({...content,tabDownloads:{...content.tabDownloads,all:[]},
    tabTorrents:{...content.tabTorrents,all:[{...torrent, status:'paused', progress:0.33}]}},scope,[])
  expect(stream.progress).toBe(33)
  expect(planJobs([stream],scope,[dest],'resume')).toHaveLength(1)
  expect(planJobs([stream],scope,[dest],'pause')).toHaveLength(0)
  expect(planJobs([stream],scope,[dest],'seed')).toHaveLength(0)
})

it('preserves archive semantics and does not attribute a live swarm to a parked item',()=>{
  const parked = {...pub,archivedAt:'2026-12-15',seeding:true}
  const archived = trackerScope([],[torrent],{...drive,items:[parked],packs:[]},'')
  const [row] = queue({...content,activeTab:'archived',tabDownloads:{...content.tabDownloads,archived:[]},
    tabTorrents:{...content.tabTorrents,archived:[]}},archived,[])
  expect(row).toMatchObject({state:'archived',progress:100,risk:false,live:undefined})
})

it('distinguishes missing Drive progress, active uploads, errors and old stream data',()=>{
  const pending = {...pub,nodeId:undefined,state:'publishing',name:'',rateBps:20}
  const incomplete = trackerScope([],[],{...drive,packs:[],items:[
    pending,{...pending,id:'next',progressBytes:60},{...pending,id:'failed',state:'failed'},
  ]},'')
  const rows = queue({...content,tabDownloads:{...content.tabDownloads,all:[]},
    tabTorrents:{...content.tabTorrents,all:[{...torrent,status:undefined,progress:1},
      {...torrent,infoHash:'other',status:undefined,progress:0.35}]}},incomplete,[])
  expect(rows.map(r=>r.state)).toEqual(['complete','downloading','uploading','uploading','failed'])
  expect(rows[2]).toMatchObject({name:pub.assetId,progress:0,nodes:[]})
  expect(rows[3]).toMatchObject({eta:2,progress:60})
})

it('paused local seeds are discoverable and can resume without re-adding the download', () => {
  const paused = trackerScope([file],[{...torrent,status:'paused'}],drive,'')
  const [row] = queue(content,paused,[dest])
  expect(row.state).toBe('paused')
  expect(planJobs([row],paused,[dest],'resume')).toHaveLength(1)
  expect(planJobs([row],paused,[dest],'pause')).toHaveLength(0)
})
