import { cleanup, render, waitFor } from '@testing-library/react'
import type { AxiosResponse, InternalAxiosRequestConfig } from 'axios'
import { afterEach, expect, it, vi } from 'vitest'
import { AuthProvider } from './AuthContext'
import { api } from '../api/http'
import { tmdbDismissRecommendation, tmdbRecommendations } from '../api/tmdb'
import { invalidateSWR } from '../lib/swrCache'

afterEach(() => { cleanup(); localStorage.clear(); invalidateSWR(); vi.restoreAllMocks() })

it('does not refresh or retry a dismissal as the next user after a late 401', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('user-a'))
  const original = api.defaults.adapter
  let rejectDismiss!: (reason: unknown) => void
  let originalConfig!: InternalAxiosRequestConfig
  const calls: string[] = []
  api.defaults.adapter = async config => {
    calls.push(String(config.url))
    if (config.url === '/recommendations/dismiss') {
      originalConfig = config
      return new Promise<AxiosResponse>((_, reject) => { rejectDismiss = reject })
    }
    return { data: config.url === '/auth/config' ? { enabled: false } : {}, status: 200, statusText: 'OK', headers: {}, config }
  }
  try {
    render(<AuthProvider><span>ready</span></AuthProvider>)
    const dismissal = tmdbDismissRecommendation('movie', 1)
    const result = dismissal.catch(error => error)
    await waitFor(() => expect(rejectDismiss).toBeDefined())
    invalidateSWR()
    localStorage.setItem('jackui:auth.access', JSON.stringify('user-b'))
    rejectDismiss(Object.assign(new Error('unauthorized'), { config: originalConfig, response: { status: 401 } }))
    expect(await result).toBeInstanceOf(Error)
    expect(calls.filter(url => url === '/recommendations/dismiss')).toHaveLength(1)
    expect(calls).not.toContain('/auth/refresh')
  } finally {
    api.defaults.adapter = original
  }
})

it('does not overwrite a new session when an older refresh finishes late', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('user-a'))
  const original = api.defaults.adapter
  let finishRefresh!: (response: AxiosResponse) => void
  let refreshConfig!: InternalAxiosRequestConfig
  const calls: string[] = []
  api.defaults.adapter = async config => {
    calls.push(String(config.url))
    if (config.url === '/recommendations/dismiss') {
      throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
    }
    if (config.url === '/auth/refresh') {
      refreshConfig = config
      return new Promise<AxiosResponse>(resolve => { finishRefresh = resolve })
    }
    return { data: config.url === '/auth/config' ? { enabled: false } : {}, status: 200, statusText: 'OK', headers: {}, config }
  }
  try {
    render(<AuthProvider><span>ready</span></AuthProvider>)
    const result = tmdbDismissRecommendation('movie', 1).catch(error => error)
    await waitFor(() => expect(finishRefresh).toBeDefined())
    invalidateSWR()
    localStorage.setItem('jackui:auth.access', JSON.stringify('user-b'))
    finishRefresh({ data: { access: 'refreshed-user-a' }, status: 200, statusText: 'OK', headers: {}, config: refreshConfig })
    expect(await result).toBeInstanceOf(Error)
    expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('user-b'))
    expect(calls.filter(url => url === '/recommendations/dismiss')).toHaveLength(1)
  } finally {
    api.defaults.adapter = original
  }
})

it('refreshes and retries a dismissal within the same session', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('user-a'))
  const original = api.defaults.adapter
  const authorizations: string[] = []
  api.defaults.adapter = async config => {
    if (config.url === '/recommendations/dismiss') {
      authorizations.push(String(config.headers.Authorization))
      if (authorizations.length === 1) throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
    }
    const data = config.url === '/auth/config' ? { enabled: false } : config.url === '/auth/refresh' ? { access: 'renewed-a' } : {}
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
  try {
    render(<AuthProvider><span>ready</span></AuthProvider>)
    await tmdbDismissRecommendation('movie', 1)
    expect(authorizations).toEqual(['Bearer user-a', 'Bearer renewed-a'])
  } finally {
    api.defaults.adapter = original
  }
})

it('refreshes a recommendations request that receives 401', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('user-a'))
  const original = api.defaults.adapter
  let requests = 0
  api.defaults.adapter = async config => {
    if (config.url === '/recommendations' && ++requests === 1) {
      throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
    }
    const data = config.url === '/auth/config' ? { enabled: false } : config.url === '/auth/refresh' ? { access: 'renewed-a' } : config.url === '/recommendations' ? [{ tmdbId: 9 }] : {}
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
  try {
    render(<AuthProvider><span>ready</span></AuthProvider>)
    expect(await tmdbRecommendations()).toEqual([{ tmdbId: 9 }])
    expect(requests).toBe(2)
  } finally { api.defaults.adapter = original }
})

it('logs out once when a request still receives 401 after refresh', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('user-a'))
  const original = api.defaults.adapter
  let logouts = 0
  api.defaults.adapter = async config => {
    if (config.url === '/recommendations/dismiss') throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
    if (config.url === '/auth/logout') logouts++
    const data = config.url === '/auth/config' ? { enabled: false } : config.url === '/auth/refresh' ? { access: 'renewed-a' } : {}
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
  try {
    render(<AuthProvider><span>ready</span></AuthProvider>)
    await expect(tmdbDismissRecommendation('movie', 1)).rejects.toThrow()
    expect(logouts).toBe(1)
    expect(localStorage.getItem('jackui:auth.access')).toBeNull()
  } finally { api.defaults.adapter = original }
})
