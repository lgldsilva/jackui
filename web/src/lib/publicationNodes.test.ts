import { describe, expect, it } from 'vitest'
import { AUTO_NODE, effectiveNode, nodeBadge, nodeOptionKey, offerNodeChoice, sortNodes } from './publicationNodes'

const node = (id: string, online: boolean, self = false) => ({ id, online, self, lastSeen: '2026-12-10T00:00:00Z' })

describe('publicationNodes', () => {
  it('offers the choice only for Drive with at least one node', () => {
    expect(offerNodeChoice(true, [node('arm', true)])).toBe(true)
    expect(offerNodeChoice(true, [])).toBe(false)
    expect(offerNodeChoice(false, [node('arm', true)])).toBe(false)
  })
  it('sorts online nodes first, then by id, without mutating', () => {
    const list = [node('zeta', false), node('homelab', true), node('arm', true)]
    expect(sortNodes(list).map(n => n.id)).toEqual(['arm', 'homelab', 'zeta'])
    expect(list[0].id).toBe('zeta')
  })
  it('keeps a pick only while it is listed', () => {
    const list = [node('arm', true)]
    expect(effectiveNode('arm', list)).toBe('arm')
    expect(effectiveNode('ghost', list)).toBe(AUTO_NODE)
    expect(effectiveNode('', list)).toBe(AUTO_NODE)
  })
  it('labels self and online state', () => {
    expect(nodeOptionKey(node('a', true))).toBe('downloads.dest.nodeOnline')
    expect(nodeOptionKey(node('a', false))).toBe('downloads.dest.nodeOffline')
    expect(nodeOptionKey(node('a', true, true))).toBe('downloads.dest.nodeSelfOnline')
    expect(nodeOptionKey(node('a', false, true))).toBe('downloads.dest.nodeSelfOffline')
  })
  it('badges the running node, marked when picked', () => {
    expect(nodeBadge({})).toBeNull()
    expect(nodeBadge({ nodeId: 'homelab' })).toEqual({ key: 'publication.card.node', node: 'homelab' })
    expect(nodeBadge({ nodeId: 'arm', targetNodeId: 'arm' })).toEqual({ key: 'publication.card.nodePicked', node: 'arm' })
  })
})
