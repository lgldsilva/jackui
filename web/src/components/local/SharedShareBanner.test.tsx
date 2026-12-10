import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { SharedShareBanner } from './SharedShareBanner'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
  Trans: ({ i18nKey, values }: { i18nKey: string; values: Record<string, string> }) => <>{`${i18nKey}:${values.user}`}</>,
}))

afterEach(cleanup)

const share = {
  id: 's1', mount: 'M', path: 'Movies', itemKind: 'dir' as const, canWrite: false,
  ownerUsername: 'alice', stale: false, createdAt: '',
}

describe('SharedShareBanner', () => {
  it('names the owner and the rights, and leaves the share', () => {
    const onExit = vi.fn()
    const { rerender } = render(<SharedShareBanner share={share} onExit={onExit} />)
    expect(screen.getByRole('status')).toHaveTextContent('local.share.bannerBy:alice · local.share.readOnly')
    fireEvent.click(screen.getByText('local.share.backToMine'))
    expect(onExit).toHaveBeenCalled()

    rerender(<SharedShareBanner share={{ ...share, canWrite: true }} onExit={onExit} />)
    expect(screen.getByRole('status')).toHaveTextContent('local.share.canEdit')
  })
})
