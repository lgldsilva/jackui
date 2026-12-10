import { useTranslation } from 'react-i18next'
import type { PublicationNode } from '../../api/publication'
import { AUTO_NODE, nodeOptionKey, sortNodes } from '../../lib/publicationNodes'

// DriveNodePicker chooses which node streams the selected files from the
// swarm and uploads them to Drive: automatic (the node serving this page)
// or a named node, each shown online/offline.
export function DriveNodePicker({ id, nodes, value, onChange }: {
  readonly id: string
  readonly nodes: readonly PublicationNode[]
  readonly value: string
  readonly onChange: (node: string) => void
}) {
  const { t } = useTranslation()
  return (
    <div className="mt-2">
      <label htmlFor={id} className="block text-xs font-medium text-text-primary mb-1">
        {t('downloads.dest.nodeLabel')}
      </label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)} className="input-field text-sm">
        <option value={AUTO_NODE}>{t('downloads.dest.nodeAuto')}</option>
        {sortNodes(nodes).map((n) => (
          <option key={n.id} value={n.id}>{t(nodeOptionKey(n), { node: n.id })}</option>
        ))}
      </select>
      <p className="text-[11px] text-text-muted mt-1">{t('downloads.dest.nodeHint')}</p>
    </div>
  )
}
