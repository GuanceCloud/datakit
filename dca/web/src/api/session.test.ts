import { notifySessionExpired, SESSION_EXPIRED } from './session'

it('signals expired browser sessions for both application and HTTP error responses', () => {
  const listener = jest.fn()
  window.addEventListener(SESSION_EXPIRED, listener)
  expect(notifySessionExpired({ code: 401, errorCode: 'session.expired' })).toBe(true)
  expect(notifySessionExpired({ code: 401, errorCode: 'auth.failed' })).toBe(true)
  expect(notifySessionExpired({ errorCode: 'auth.failed' }, 401)).toBe(true)
  expect(notifySessionExpired({ errorCode: 'ft.AuthTokenFailed' })).toBe(true)
  expect(listener).toHaveBeenCalledTimes(4)
  window.removeEventListener(SESSION_EXPIRED, listener)
})

it('does not confuse authorization, upstream failure or a DataKit token with browser expiry', () => {
  const listener = jest.fn()
  window.addEventListener(SESSION_EXPIRED, listener)
  expect(notifySessionExpired({ code: 403, errorCode: 'permission.denied' })).toBe(false)
  expect(notifySessionExpired({ code: 403, errorCode: 'ft.Forbidden' })).toBe(false)
  expect(notifySessionExpired({ code: 500, errorCode: 'auth.failed' })).toBe(false)
  expect(notifySessionExpired({ code: 401, errorCode: 'datakit.token.invalid' })).toBe(false)
  expect(listener).not.toHaveBeenCalled()
  window.removeEventListener(SESSION_EXPIRED, listener)
})
