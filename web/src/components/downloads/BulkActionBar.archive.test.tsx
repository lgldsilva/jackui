import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { BulkActionBar } from './BulkActionBar'
import i18n from '../../lib/i18n'

afterEach(cleanup)

function bar(archivedView: boolean, onBatchArchive = vi.fn()) {
  render(<BulkActionBar selectedCount={2} allSelected={false} bulkBusy={false}
    onBatchPause={vi.fn()} onBatchResume={vi.fn()} onPromoteSelected={vi.fn()} onBatchDelete={vi.fn()}
    onToggleSelectAll={vi.fn()} archivedView={archivedView} onBatchArchive={onBatchArchive} />)
  return onBatchArchive
}

const button = (key: string) => screen.queryByRole('button', { name: new RegExp(i18n.t(key)) })

describe('BulkActionBar — archive', () => {
  it('archives from a normal tab', async () => {
    const onBatchArchive = bar(false)
    expect(button('downloads.page.pause')).not.toBeNull()
    await userEvent.setup().click(button('archive.archive')!)
    expect(onBatchArchive).toHaveBeenCalledWith(true)
  })

  it('unarchives from the archived tab, without transfer actions', async () => {
    const onBatchArchive = bar(true)
    expect(button('downloads.page.pause')).toBeNull()
    expect(button('downloads.page.promote')).toBeNull()
    await userEvent.setup().click(button('archive.unarchive')!)
    expect(onBatchArchive).toHaveBeenCalledWith(false)
  })
})
