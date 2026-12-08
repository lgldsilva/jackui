import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, fireEvent, waitFor, cleanup } from '@testing-library/react'
import { useLocalDragDrop, DRAG_MIME } from './useLocalDragDrop'
import type { LocalEntry } from '../../api/client'

const mockLocalMove = vi.fn()
const mockLocalUpload = vi.fn()
vi.mock('../../api/client', () => ({
  localMove: (...args: unknown[]) => mockLocalMove(...args),
  localUpload: (...args: unknown[]) => mockLocalUpload(...args),
}))

afterEach(() => {
  cleanup()
  mockLocalMove.mockReset()
  mockLocalUpload.mockReset()
})

const entry: LocalEntry = { name: 'a.mp4', path: 'a.mp4', isDir: false, size: 10, modTime: '', isPlayable: true }

function Harness(props: { onRefresh: () => void; onError: (m: string) => void; onNotice: (m: string) => void }) {
  const dd = useLocalDragDrop({
    activeMount: 'Data',
    path: 'sub',
    canUpload: true,
    canMove: true,
    selected: new Set(),
    onClearSelection: vi.fn(),
    ...props,
  })
  return (
    <div
      role="region"
      aria-label="dropzone"
      data-testid="zone"
      onDragOver={dd.handleOsDragOver}
      onDragLeave={dd.handleOsDragLeave}
      onDrop={dd.handleOsDrop}
    >
      <button type="button" data-testid="drag" onDragStart={(e) => dd.handleDragStartEntry(e, entry)} />
      <button type="button" data-testid="move" onClick={() => void dd.handleMoveEntriesToFolder(['a.mp4'], 'dest')} />
      <span data-testid="active">{String(dd.osDragActive)}</span>
    </div>
  )
}

describe('useLocalDragDrop', () => {
  it('handles internal drag-to-move and OS file drop upload', async () => {
    mockLocalMove.mockResolvedValue({})
    mockLocalUpload.mockResolvedValue({ uploaded: 'pic.heic', path: 'sub/pic.heic' })
    const onRefresh = vi.fn()
    const onError = vi.fn()
    const onNotice = vi.fn()

    const { getByTestId } = render(<Harness onRefresh={onRefresh} onError={onError} onNotice={onNotice} />)

    const setData = vi.fn()
    fireEvent.dragStart(getByTestId('drag'), { dataTransfer: { setData, effectAllowed: '' } })
    expect(setData).toHaveBeenCalledWith(DRAG_MIME, JSON.stringify(['a.mp4']))

    fireEvent.click(getByTestId('move'))
    await waitFor(() => expect(mockLocalMove).toHaveBeenCalledWith('Data', 'a.mp4', 'Data', 'dest'))
    expect(onRefresh).toHaveBeenCalledTimes(1)

    fireEvent.dragOver(getByTestId('zone'), { dataTransfer: { types: ['Files'], dropEffect: '' } })
    expect(getByTestId('active').textContent).toBe('true')

    const file = new File(['abc'], 'pic.heic', { type: 'image/heic' })
    fireEvent.drop(getByTestId('zone'), { dataTransfer: { files: [file] } })
    await waitFor(() => expect(mockLocalUpload).toHaveBeenCalledWith('Data', 'sub', file))
    expect(onNotice).toHaveBeenCalled()
  })
})
