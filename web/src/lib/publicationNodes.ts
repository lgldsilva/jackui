// Pure helpers for the "execution node" choice of a Drive upload.
import type { PublicationNode } from '../api/publication'

// '' is "automatic": the node serving the request runs the upload.
export const AUTO_NODE = ''

// offerNodeChoice: the picker is shown only for a Drive destination and when
// the server lists at least one node.
export function offerNodeChoice(driveSelected: boolean, nodes: readonly PublicationNode[]): boolean {
  return driveSelected && nodes.length > 0
}

// sortNodes puts online nodes first, then by id, so the likely pick is on top.
export function sortNodes(nodes: readonly PublicationNode[]): PublicationNode[] {
  return [...nodes].sort((a, b) => Number(b.online) - Number(a.online) || a.id.localeCompare(b.id))
}

// effectiveNode keeps a pick only while the server still lists it; otherwise
// it falls back to automatic (a stale id would be refused with 409).
export function effectiveNode(pick: string, nodes: readonly PublicationNode[]): string {
  return pick && nodes.some(n => n.id === pick) ? pick : AUTO_NODE
}

// nodeOptionKey is the i18n key of one node's option label.
export function nodeOptionKey(n: PublicationNode): string {
  if (n.self) return n.online ? 'downloads.dest.nodeSelfOnline' : 'downloads.dest.nodeSelfOffline'
  return n.online ? 'downloads.dest.nodeOnline' : 'downloads.dest.nodeOffline'
}

// nodeBadge is the card's node label: the node running the publication,
// marked when the owner picked it. null when the server did not say.
export function nodeBadge(p: { readonly nodeId?: string; readonly targetNodeId?: string }): { key: string; node: string } | null {
  if (!p.nodeId) return null
  return { key: p.targetNodeId ? 'publication.card.nodePicked' : 'publication.card.node', node: p.nodeId }
}
