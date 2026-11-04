import React from 'react'
import { act, fireEvent, render, screen } from '@testing-library/react'
import AIXManagement from './AIXManagement'

const mockNavigate = jest.fn(), mockQuery = jest.fn(), mockReload = jest.fn(), mockConfirm = jest.fn()
const mockSuccess = jest.fn(), mockError = jest.fn()
const mockT = (key: string) => key
let mockId = '1'
jest.mock('react-router-dom', () => ({ useNavigate: () => mockNavigate, useParams: () => ({ datakitId: mockId }) }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: mockT }) }))
jest.mock('src/pages/Dashboard/Dashboard', () => ({
  DashboardContext: require('react').createContext({ currentWorkspace: { uuid: 'ws-1' } }),
}))
jest.mock('src/store/baseApi', () => ({ getMsg: (error) => error?.message || '' }));
jest.mock('src/store/datakitApi', () => ({
  useLazyGetDatakitListByIDQuery: () => [mockQuery],
  useLazyReloadDatakitQuery: () => [mockReload, { isFetching: false }],
}))
jest.mock('antd', () => ({
  App: { useApp: () => ({ modal: { confirm: mockConfirm }, message: { success: mockSuccess, error: mockError } }) },
  Alert: ({ message }) => <div>{message}</div>, Spin: () => <div>loading</div>,
  Button: ({ children, onClick }) => <button onClick={onClick}>{children}</button>,
}))
jest.mock('./AIXConfig', () => ({ datakit, onClose, onRestart }) =>
  <div>config-{datakit.id}<button onClick={onClose}>back</button><button onClick={onRestart}>restart</button></div>)

const host = { id: '1', conn_id: 'connection-1', os: 'aix', workspace_uuid: 'ws-1', status: 'running', alive: true }
beforeEach(() => {
  jest.clearAllMocks()
  mockId = '1'
  mockQuery.mockReturnValue({ unwrap: () => Promise.resolve({ success: true, content: [host] }) })
  mockReload.mockReturnValue({ unwrap: () => Promise.resolve({ success: true }) })
})

it('loads the AIX host within the workspace and confirms restart', async () => {
  render(<AIXManagement />)
  await screen.findByText('config-1')
  expect(mockQuery).toHaveBeenCalledWith({ ids: '1', agentType: 'datakitaix', workspaceUUID: 'ws-1' })
  fireEvent.click(screen.getByText('restart'))
  expect(mockReload).not.toHaveBeenCalled()
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockReload).toHaveBeenCalledWith(host)
  expect(mockNavigate).toHaveBeenCalledWith('/dashboard/aix')
})

it.each([
  { ...host, os: 'linux' }, { ...host, workspace_uuid: 'ws-2' }, { ...host, alive: false },
])('does not manage a wrong-type, foreign-workspace, or disconnected host', async row => {
  mockQuery.mockReturnValue({ unwrap: () => Promise.resolve({ success: true, content: [row] }) })
  render(<AIXManagement />)
  await screen.findByText('datakit.operation_disabled.not_running')
  expect(screen.queryByText('config-1')).not.toBeInTheDocument()
})

it('does not execute an old restart confirmation after leaving the page', async () => {
  const view = render(<AIXManagement />)
  await screen.findByText('config-1')
  fireEvent.click(screen.getByText('restart'))
  view.unmount()
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockReload).not.toHaveBeenCalled()
})

it('resolves the replacement row by connection identity before restarting', async () => {
  render(<AIXManagement />)
  await screen.findByText('config-1')
  const replacement = { ...host, id: '2' }
  mockQuery.mockReturnValue({ unwrap: () => Promise.resolve({ success: true, content: [replacement] }) })
  fireEvent.click(screen.getByText('restart'))
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockQuery).toHaveBeenLastCalledWith({ conn_ids: 'connection-1', agentType: 'datakitaix', workspaceUUID: 'ws-1' })
  expect(mockReload).toHaveBeenCalledWith(replacement)
})

it.each([
  [], [{ ...host, os: 'linux' }], [{ ...host, workspace_uuid: 'ws-2' }],
  [{ ...host, conn_id: 'another' }], [{ ...host, alive: false }],
])('does not restart an absent or mismatched refreshed host', async (...rows) => {
  render(<AIXManagement />)
  await screen.findByText('config-1')
  mockQuery.mockReturnValue({ unwrap: () => Promise.resolve({ success: true, content: rows }) })
  fireEvent.click(screen.getByText('restart'))
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockReload).not.toHaveBeenCalled()
  expect(mockError).toHaveBeenCalled()
})

it('does not restart if the page is left during connection lookup', async () => {
  const view = render(<AIXManagement />)
  await screen.findByText('config-1')
  let finish: (value: any) => void = () => {}
  mockQuery.mockReturnValue({ unwrap: () => new Promise(resolve => { finish = resolve }) })
  fireEvent.click(screen.getByText('restart'))
  const pending = mockConfirm.mock.calls[0][0].onOk()
  view.unmount()
  await act(async () => { finish({ success: true, content: [{ ...host, id: '2' }] }); await pending })
  expect(mockReload).not.toHaveBeenCalled()
})
