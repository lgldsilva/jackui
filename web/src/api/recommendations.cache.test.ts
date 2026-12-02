import { afterEach, expect, it, vi } from 'vitest'
import { waitFor } from '@testing-library/react'
import { api } from './http'
import { setRevealHidden } from '../lib/reveal'
import { invalidateSWR } from '../lib/swrCache'
import { tmdbDismissRecommendation, tmdbRecommendations } from './tmdb'

afterEach(() => { setRevealHidden(false); invalidateSWR(); vi.restoreAllMocks() })

it('keeps hidden and visible recommendations in separate caches', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValueOnce({ data: [{ becauseOf: 'hidden' }] }).mockResolvedValueOnce({ data: [{ becauseOf: 'visible' }] })
  setRevealHidden(true)
  expect(await tmdbRecommendations()).toEqual([{ becauseOf: 'hidden' }])
  setRevealHidden(false)
  expect(await tmdbRecommendations()).toEqual([{ becauseOf: 'visible' }])
  expect(get).toHaveBeenCalledTimes(2)
  expect(get.mock.calls[0][1]?.headers).toMatchObject({ 'X-JackUI-Reveal-Hidden': '1' })
  expect(get.mock.calls[1][1]?.headers).toMatchObject({ 'X-JackUI-Reveal-Hidden': '0' })
})

it('waits for a pending dismissal before loading recommendations on another page', async () => {
  let finish!: (value: unknown) => void
  vi.spyOn(api, 'post').mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [] })
  const dismiss = tmdbDismissRecommendation('movie', 1)
  const home = tmdbRecommendations()
  await Promise.resolve()
  expect(get).not.toHaveBeenCalled()
  finish({ status: 200, data: {} })
  await dismiss
  expect(await home).toEqual([])
  expect(get).toHaveBeenCalledTimes(1)
})

it('retries both curtain variants when a dismissal races in-flight lists', async () => {
  let finishDismiss!: (value: unknown) => void
  const finishLists: Array<(value: unknown) => void> = []
  vi.spyOn(api, 'post').mockImplementation(() => new Promise(resolve => { finishDismiss = resolve }))
  const get = vi.spyOn(api, 'get').mockImplementation(() => new Promise(resolve => { finishLists.push(resolve) }))
  const closed = tmdbRecommendations()
  setRevealHidden(true)
  const open = tmdbRecommendations()
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  const dismiss = tmdbDismissRecommendation('movie', 1)
  get.mockResolvedValue({ data: [] })
  finishLists.forEach(finish => finish({ data: [{ tmdbId: 1 }] }))
  finishDismiss({ status: 200, data: {} })
  await dismiss
  expect(await closed).toEqual([])
  expect(await open).toEqual([])
  expect(get).toHaveBeenCalledTimes(4)
})

it('does not block the next session on an earlier session dismissal', async () => {
  let finish!: (value: unknown) => void
  vi.spyOn(api, 'post').mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [{ tmdbId: 2 }] })
  const oldDismiss = tmdbDismissRecommendation('movie', 1)
  const oldHome = tmdbRecommendations()
  invalidateSWR()
  const newHome = tmdbRecommendations()
  expect(await newHome).toEqual([{ tmdbId: 2 }])
  expect(get).toHaveBeenCalledTimes(1)
  finish({ status: 200, data: {} })
  await oldDismiss
  expect(await oldHome).toEqual([])
})

it('rejects a dismissal when the server reports an error', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ status: 500, data: {} })
  await expect(tmdbDismissRecommendation('movie', 1)).rejects.toThrow()
})

it('does not cache a failed recommendations request', async () => {
  const get = vi.spyOn(api, 'get').mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ data: [{ tmdbId: 3 }] })
  expect(await tmdbRecommendations()).toEqual([])
  expect(await tmdbRecommendations()).toEqual([{ tmdbId: 3 }])
  expect(get).toHaveBeenCalledTimes(2)
})
