import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import SessionExpired from './SessionExpired'
import { SESSION_EXPIRED, SESSION_RESTORED } from 'src/api/session'

jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

afterEach(() => jest.restoreAllMocks())

it('deduplicates expiration prompts and preserves the editor while signing in in a new window', async () => {
  render(<><textarea aria-label="draft" defaultValue="unsaved YAML" /><SessionExpired /></>)
  act(() => { window.dispatchEvent(new Event(SESSION_EXPIRED)); window.dispatchEvent(new Event(SESSION_EXPIRED)) })
  expect(screen.getAllByRole('dialog')).toHaveLength(1)
  expect(screen.getByRole('link', { name: 'session.login' })).toHaveAttribute('href', '/console/dca')
  expect(screen.getByRole('link', { name: 'session.login' })).toHaveAttribute('target', '_blank')
  const restored = jest.fn()
  window.addEventListener(SESSION_RESTORED, restored)
  const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({ ok: true,
    json: async () => ({ success: false, code: 401, errorCode: 'session.expired' }),
  } as Response)
  fireEvent.click(screen.getByRole('button', { name: 'session.resume' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('session.still_expired')
  expect(restored).not.toHaveBeenCalled()
  fetchMock.mockResolvedValue({ ok: true, json: async () => ({ success: true, code: 200 }) } as Response)
  fireEvent.click(screen.getByRole('button', { name: 'session.resume' }))
  await waitFor(() => expect(restored).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(screen.getByLabelText('draft')).toHaveValue('unsaved YAML')
  window.removeEventListener(SESSION_RESTORED, restored)
})

it.each(['network', 'service'])('keeps the prompt and reports a %s failure separately from expiry', async (kind) => {
  const request = jest.spyOn(global, 'fetch')
  if (kind === 'network') request.mockRejectedValue(new Error('offline'))
  else request.mockResolvedValue({ ok: false, status: 503,
    json: async () => ({ code: 503, success: false, errorCode: 'service.unavailable' }),
  } as Response)
  render(<SessionExpired />)
  act(() => { window.dispatchEvent(new Event(SESSION_EXPIRED)) })
  fireEvent.click(screen.getByRole('button', { name: 'session.resume' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('session.check_failed')
  expect(screen.getByRole('dialog')).toBeInTheDocument()
})
