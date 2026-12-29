import { beforeEach, expect, it, vi } from 'vitest'
import i18n from '../../lib/i18n'
import type { DownloadEntry } from '../../api/client'

const { batch, notify } = vi.hoisted(() => ({ batch: vi.fn(), notify: vi.fn() }))
vi.mock('../../api/client', () => ({ streamDropBatch: batch, streamDrop: vi.fn() }))
vi.mock('../Toast', () => ({ notify }))
import { dropStreamsOfRemoved } from './streamDrops'

const rows = ['a', 'a', 'b'].map(infoHash => ({ infoHash }) as DownloadEntry)
beforeEach(() => { vi.clearAllMocks() })

it.each([
  ['refused', () => batch.mockResolvedValue({ dropped: 1, total: 2, failed: ['b'] }), 1],
  ['unanswered', () => batch.mockRejectedValue(new Error('500')), 2],
])('tells which streams stayed after the removal: %s', async (_, answer, count) => {
  answer()
  await dropStreamsOfRemoved(rows)
  expect(batch).toHaveBeenCalledWith(['a', 'b'], true)
  expect(notify).toHaveBeenCalledWith(i18n.t('manager.remove.streamsStayed', { count }), 'error')
})

it('is silent when every stream ended', async () => {
  batch.mockResolvedValue({ dropped: 2, total: 2, failed: [] })
  await dropStreamsOfRemoved(rows)
  await dropStreamsOfRemoved([])
  expect(batch).toHaveBeenCalledTimes(1)
  expect(notify).not.toHaveBeenCalled()
})
