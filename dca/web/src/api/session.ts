export const SESSION_EXPIRED = 'dca-session-expired'
export const SESSION_RESTORED = 'dca-session-restored'

// Both request clients use this signal without clearing state or navigating away
// from an editor. A 403 or a DataKit's own token error is not a browser expiry.
export function isSessionExpired(response: { code?: number; errorCode?: string } | undefined, status?: number): boolean {
  if (!response) return false
  return response.errorCode === 'session.expired'
    || response.errorCode === 'ft.AuthTokenFailed'
    || ((response.code === 401 || status === 401) && response.errorCode === 'auth.failed')
}

export function notifySessionExpired(response: { code?: number; errorCode?: string } | undefined, status?: number): boolean {
  const expired = isSessionExpired(response, status)
  if (expired) window.dispatchEvent(new Event(SESSION_EXPIRED))
  return expired
}
