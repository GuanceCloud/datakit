import { TextEncoder } from 'util'
import { ReviewContentCache, configDiff, configRequest } from './bulkConfig'
import { SESSION_EXPIRED } from './session'

test.each([
  ['[[inputs.cpu]]', '[[inputs.cpu]]\n  interval = "15s"\n'],
  ['a\nb\nc\n', 'a\nx\nc\n'],
  ['', 'new\n'], ['old\n', ''], ['same', 'same'], ['tag="😀"\n', 'tag="😃"\n'],
])('difference review preserves both complete files, including final newlines', (before, after) => {
  const diff = configDiff(before, after)
  expect(diff.prefix + diff.before + diff.suffix).toBe(before)
  expect(diff.prefix + diff.after + diff.suffix).toBe(after)
})

test('browser task requests use session cookies and idempotency without API keys', async () => {
  const previous = global.fetch
  const fetchMock = jest.fn().mockResolvedValue({ ok: true, status: 202, json: async () => ({ success: true, content: { id: 'task' } }) })
  global.fetch = fetchMock
  try {
    await expect(configRequest('/tasks', { method: 'POST', key: 'request-1', body: { operation: 'create' } })).resolves.toEqual({ id: 'task' })
    expect(fetchMock).toHaveBeenCalledWith('/api/bulk-config/tasks', expect.objectContaining({ credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': 'request-1' } }))
  } finally { global.fetch = previous }
})

test('session expiry invokes the existing sign-in recovery flow', async () => {
  const previous = global.fetch
  global.fetch = jest.fn().mockResolvedValue({ ok: false, status: 401, json: async () => ({ success: false, code: 401, errorCode: 'session.expired' }) })
  const expired = jest.fn()
  window.addEventListener(SESSION_EXPIRED, expired)
  try {
    await expect(configRequest('/tasks')).rejects.toMatchObject({ code: 'session.expired' })
    expect(expired).toHaveBeenCalledTimes(1)
  } finally { global.fetch = previous; window.removeEventListener(SESSION_EXPIRED, expired) }
})


test('precheck shares repeated host bodies and enforces a UTF-8 byte budget', () => {
  const previous = global.TextEncoder
  Object.defineProperty(global, 'TextEncoder', { value: TextEncoder, configurable: true })
  try {
    const cache = new ReviewContentCache(6)
    for (let i = 0; i < 5000; i++) expect(cache.retain('配置')).toBe('配置')
    expect(() => cache.retain('a')).toThrow('Precheck content limit')
    expect(cache.retain('配置')).toBe('配置')
  } finally { Object.defineProperty(global, 'TextEncoder', { value: previous, configurable: true }) }
})
