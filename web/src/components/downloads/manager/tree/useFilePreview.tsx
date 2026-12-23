import { lazy, Suspense, useState } from 'react'
import { previewRawURL } from '../../../../api/preview'
import type { DirNode } from '../../../../lib/fileTree'
import { getFileIndicesUnder } from '../../../../lib/treeSelect'
import { detectViewerKind } from '../../../viewer/viewerKind'
import type { FileRow } from '../files'
import { openAction, pathOf } from './fileActions'

const FilePreviewModal = lazy(() => import('../../../FilePreviewModal'))

const isImage = (row: FileRow) => detectViewerKind(pathOf(row)) === 'image'

/** The viewer over the list. An image opens among the others that are listed,
 * in the same order. What it shows is fixed when it opens, so a poll neither
 * closes it nor changes the picture. */
export function useFilePreview(rows: readonly FileRow[], root: DirNode) {
  const [shown, setShown] = useState<{ row: FileRow; images: FileRow[] }>()
  function show(row: FileRow) {
    const listed = isImage(row) ? getFileIndicesUnder(root).map(i => rows[i]).filter(r => isImage(r) && openAction(r) === 'view') : []
    setShown({ row, images: listed.some(r => r.id === row.id) ? listed : [row] })
  }
  const url = (r: FileRow) => previewRawURL(r.hash, r.fileIndex!)
  return {
    show,
    modal: shown && <Suspense fallback={null}>
      <FilePreviewModal key={shown.row.id} infoHash={shown.row.hash} fileIdx={shown.row.fileIndex!} filePath={pathOf(shown.row)} fileSize={shown.row.size}
        imageItems={shown.images.map(r => ({ label: pathOf(r), url: url(r) }))} imageStart={shown.images.findIndex(r => r.id === shown.row.id)}
        onClose={() => setShown(undefined)}/>
    </Suspense>,
  }
}
