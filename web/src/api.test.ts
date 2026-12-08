import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError, formatDate, formatSize } from './api'

afterEach(() => vi.unstubAllGlobals())

function mockFetch(status: number, body: unknown) {
  const fn = vi.fn().mockResolvedValue({ ok: status < 400, status, json: () => Promise.resolve(body) })
  vi.stubGlobal('fetch', fn)
  return fn
}

describe('formatSize', () => {
  it.each([
    [0, '0 B'],
    [1023, '1023 B'],
    [2048, '2 KB'],
    [5 * 1024 * 1024, '5.0 MB'],
  ])('%i -> %s', (n, want) => expect(formatSize(n)).toBe(want))
})

describe('formatDate', () => {
  it('is empty without timestamp', () => expect(formatDate(0)).toBe(''))
  it('shows only the time for today', () => {
    expect(formatDate(Math.floor(Date.now() / 1000))).toMatch(/^\d{1,2}:\d{2}$/)
  })
  it('shows the year for older dates', () => {
    expect(formatDate(Date.UTC(2001, 5, 15, 12) / 1000)).toBe('15.6.2001')
  })
})

describe('api', () => {
  it('builds the email query without empty filters', async () => {
    const fetchMock = mockFetch(200, { items: [], total: 0, page: 2, page_size: 50 })
    await api.emails({ q: 'rechnung', account: 0, folder: '', page: 2, deleted: 'hide' })
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/emails?q=rechnung&deleted=hide&page=2')
    expect(init.method).toBe('GET')
  })

  it('sends account and folder filters', async () => {
    const fetchMock = mockFetch(200, {})
    await api.emails({ q: '', account: 3, folder: 'Posteingang/Sub', page: 1, deleted: '' })
    expect(fetchMock.mock.calls[0][0]).toBe('/api/emails?account=3&folder=Posteingang%2FSub&page=1')
  })

  it('sends JSON bodies', async () => {
    const fetchMock = mockFetch(200, { ok: true })
    await api.login('bob', 'secret123')
    const init = fetchMock.mock.calls[0][1]
    expect(init.headers).toEqual({ 'Content-Type': 'application/json' })
    expect(JSON.parse(init.body)).toEqual({ username: 'bob', password: 'secret123' })
  })

  it('throws ApiError with the server message', async () => {
    mockFetch(401, { error: 'Nicht angemeldet' })
    await expect(api.session()).rejects.toMatchObject({ status: 401, message: 'Nicht angemeldet' })
    await expect(api.session()).rejects.toBeInstanceOf(ApiError)
  })

  it('falls back to a generic message without JSON body', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false, status: 502, json: () => Promise.reject(new Error('no json')) }))
    await expect(api.session()).rejects.toMatchObject({ status: 502, message: 'Fehler 502' })
  })
})
