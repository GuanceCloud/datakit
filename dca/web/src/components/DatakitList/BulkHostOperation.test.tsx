// @ts-nocheck
import React from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
const mockT = (key, params) => key === 'host_explorer.bulk_progress'
 ? `${key}:${params.verified}:${params.pending}:${params.failed}:${params.unconfirmed}:${params.skipped}`
 : params?.count === undefined ? key : key + ':' + params.count
const mockHosts = [
  { id: '1', conn_id: 'stable-1', host_name: 'good', status: 'running', alive: true, start_time: 10, version: '1.0.0' },
  { id: '2', conn_id: 'stable-2', host_name: 'bad', status: 'running', alive: true, start_time: 10, version: '1.0.0' },
  { id: '3', conn_id: 'stable-3', host_name: 'container', status: 'running', alive: true, run_in_container: true, start_time: 10 }
]
const mockGetByID = jest.fn()
const mockRestart = jest.fn()
const mockUpgrade = jest.fn()
const mockRequestURL = jest.fn()
// Jest 27 does not honor this dependency's conditional CommonJS export.
jest.mock('@standard-schema/utils', () => require('../../../node_modules/@standard-schema/utils/dist/index.cjs'))
let mockDispatch
jest.mock('src/hooks', () => ({ useAppDispatch: () => mockDispatch }))
jest.mock('src/store/baseApi', () => ({
 baseApi: require('@reduxjs/toolkit/query/react').createApi({
  reducerPath: 'bulkTestApi',
  baseQuery: async ({ url }) => {
   mockRequestURL(url)
   const params = new URLSearchParams(url.split('?')[1])
   const request = url.includes('listByID') ? mockGetByID(Object.fromEntries(params)) :
    url.includes('restart') ? mockRestart(mockHosts.find(host => host.id === params.get('datakit_id'))) : mockUpgrade(Object.fromEntries(params))
   return { data: await request.unwrap() }
  },
  endpoints: () => ({})
 })
}))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: mockT }) }))
jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => true }))
jest.mock('src/helper/helper', () => ({
 isContainerMode: host => !!host.run_in_container, isDatakitManagement: host => host?.status === 'running',
 isDatakitSessionLost: host => host?.alive === false, getLatestDatakitVersion: (_version, versions) => versions.v1,
 compareDatakitAIXVersions: (current, target) => current.localeCompare(target, undefined, { numeric: true }),
 compareDatakitVersions: (current, target) => current.localeCompare(target, undefined, { numeric: true })
}))
jest.mock('antd', () => ({
 Modal: ({ children, footer }) => <div>{children}{footer}</div>,
 Alert: ({ message, description }) => <div>{message}{description}</div>,
 Space: ({ children }) => <div>{children}</div>,
 Tag: ({ children }) => <span>{children}</span>,
 Button: ({ children, onClick, disabled }) => <button onClick={onClick} disabled={disabled}>{children}</button>,
 Checkbox: ({ checked, onChange, children }) => <label><input type="checkbox" checked={checked} onChange={onChange} />{children}</label>,
 Table: ({ dataSource, columns }) => <div>{dataSource.map(row => <div key={row.host.id}>{columns.map((column, index) => <span key={index}>{column.render(undefined, row)}</span>)}</div>)}</div>
}))
const { BulkHostOperation } = require('./BulkHostOperation')
const api = require('src/store/datakitApi').default
const { configureStore } = require('@reduxjs/toolkit')
let store
beforeEach(() => {
 jest.clearAllMocks()
 store = configureStore({ reducer: { [api.reducerPath]: api.reducer }, middleware: getDefault => getDefault().concat(api.middleware) })
 mockDispatch = store.dispatch
})
afterEach(() => { store.dispatch(api.util.resetApiState()); jest.useRealTimers() })
test('skips unsupported targets, verifies recovery and retries only failed hosts', async () => {
 jest.useFakeTimers()
 let recovered = false
 mockGetByID.mockImplementation(({ ids, conn_ids }) => ({ unwrap: () => Promise.resolve({ success: true, content: mockHosts.filter(host => conn_ids ? conn_ids.split(',').includes(host.conn_id) : ids.split(',').includes(host.id)).map(host => ({ ...host, id: recovered && host.id === '1' ? 'new-row-after-restart' : host.id, start_time: recovered ? 20 : 10 })) }) }))
 mockRestart.mockImplementation(host => ({ unwrap: () => Promise.resolve({ success: host.id !== '2', message: 'simulated failure' }) }))
 render(<BulkHostOperation hosts={mockHosts} operation="restart" versions={{}} onClose={jest.fn()} />)
 await waitFor(() => expect(screen.getByText('host_explorer.results.skipped')).toBeInTheDocument())
 const execute = screen.getByText('host_explorer.execute:2')
 expect(execute).toBeDisabled()
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(execute)
 await waitFor(() => expect(screen.getByText('host_explorer.results.failed')).toBeInTheDocument())
 expect(screen.getByText('host_explorer.results.pending')).toBeInTheDocument()
 expect(screen.getByText('host_explorer.bulk_progress:0:1:1:0:1', { exact: false })).toBeInTheDocument()
 expect(screen.queryByText('host_explorer.results.verified')).not.toBeInTheDocument()
 expect(mockRestart).toHaveBeenCalledTimes(2)
 recovered = true
 await act(async () => { jest.advanceTimersByTime(5000) })
 await waitFor(() => expect(screen.getByText('host_explorer.results.verified')).toBeInTheDocument())
 expect(screen.getByText('host_explorer.bulk_progress:1:0:1:0:1', { exact: false })).toBeInTheDocument()
 mockRestart.mockImplementation(host => ({ unwrap: () => Promise.resolve({ success: true }) }))
 fireEvent.click(screen.getByText('host_explorer.retry_failed:1'))
 await waitFor(() => expect(mockRestart).toHaveBeenCalledTimes(3))
 expect(mockGetByID).toHaveBeenCalledWith({ conn_ids: 'stable-1' })
 expect(mockRestart.mock.calls.map(([host]) => host.id)).toEqual(['1', '2', '2'])
 jest.useRealTimers()
})


test('keeps parallel host lookups subscribed until both out-of-order responses arrive', async () => {
 let releaseFirst
 mockGetByID.mockImplementation(({ conn_ids }) => ({ unwrap: () => conn_ids === 'stable-1' ? new Promise(resolve => { releaseFirst = resolve }) :
  Promise.resolve({ success: true, content: mockHosts.filter(host => conn_ids.split(',').includes(host.conn_id)) }) }))
 mockRestart.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true }) }))
 render(<BulkHostOperation hosts={mockHosts.slice(0, 2)} operation="restart" versions={{}} onClose={jest.fn()} />)
 await waitFor(() => expect(screen.getByText('host_explorer.execute:2')).toBeInTheDocument())
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(screen.getByText('host_explorer.execute:2'))
 await waitFor(() => expect(mockRestart).toHaveBeenCalledTimes(1))
 expect(mockRestart.mock.calls[0][0].id).toBe('2')
 await act(async () => { releaseFirst({ success: true, content: [mockHosts[0]] }) })
 await waitFor(() => expect(mockRestart).toHaveBeenCalledTimes(2))
 expect(screen.getAllByText('host_explorer.results.pending')).toHaveLength(2)
 expect(screen.queryByText('host_explorer.results.failed')).not.toBeInTheDocument()
})

test('verifies an upgrade only after the target version reconnects under the stable identity', async () => {
 jest.useFakeTimers()
 let version = '1.0.0'
 mockGetByID.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true, content: [{ ...mockHosts[0], id: version === '1.1.0' ? 'new-upgraded-row' : '1', version }] }) }))
 mockUpgrade.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true }) }))
 render(<BulkHostOperation hosts={[mockHosts[0]]} operation="upgrade" versions={{ v1: '1.1.0' }} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:1')
 expect(screen.getByText('1.0.0')).toBeInTheDocument()
 expect(screen.getByText('1.1.0')).toBeInTheDocument()
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(screen.getByText('host_explorer.execute:1'))
 await waitFor(() => expect(mockUpgrade).toHaveBeenCalledTimes(1))
 expect(mockUpgrade).toHaveBeenCalledWith({ datakit_id: '1', version: '1.1.0' })
 expect(screen.getByText('host_explorer.results.pending')).toBeInTheDocument()
 await act(async () => { jest.advanceTimersByTime(5000) })
 expect(screen.queryByText('host_explorer.results.verified')).not.toBeInTheDocument()
 version = '1.1.0'
 await act(async () => { jest.advanceTimersByTime(5000) })
 expect(await screen.findByText('host_explorer.results.verified')).toBeInTheDocument()
 expect(mockGetByID).toHaveBeenLastCalledWith({ conn_ids: 'stable-1' })
 expect(mockRestart).not.toHaveBeenCalled()
})

test('preserves submitted targets, failures, pinned versions and timeout across catalogue refreshes', async () => {
 jest.useFakeTimers()
 let version = '1.0.0'
 mockGetByID.mockImplementation(({ conn_ids }) => ({ unwrap: async () => ({ success: true, content: mockHosts.filter(host => conn_ids.split(',').includes(host.conn_id)).map(host => ({ ...host, version })) }) }))
 mockUpgrade.mockImplementation(({ datakit_id }) => ({ unwrap: async () => ({ success: datakit_id === '1', message: 'rejected' }) }))
 const view = render(<BulkHostOperation hosts={mockHosts.slice(0, 2)} operation="upgrade" versions={{ v1: '1.1.0' }} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:2')
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(screen.getByText('host_explorer.execute:2'))
 await screen.findByText('host_explorer.results.failed')
 await act(async () => { jest.advanceTimersByTime(60000) })
 view.rerender(<BulkHostOperation hosts={[...mockHosts.slice(0, 2)]} operation="upgrade" versions={{ v1: '1.2.0' }} onClose={jest.fn()} />)
 expect(screen.getByText('host_explorer.results.pending')).toBeInTheDocument()
 expect(screen.getByText('host_explorer.results.failed')).toBeInTheDocument()
 expect(screen.queryByText('host_explorer.results.ready')).not.toBeInTheDocument()
 expect(screen.queryByText('1.2.0')).not.toBeInTheDocument()
 expect(mockUpgrade).toHaveBeenCalledTimes(2)
 // The original submission time still bounds the wait after the refresh.
 await act(async () => { jest.advanceTimersByTime(65000) })
 expect(screen.getByText('host_explorer.results.unconfirmed')).toBeInTheDocument()
 expect(screen.getByText('host_explorer.retry_failed:1')).toBeEnabled()
 mockUpgrade.mockImplementation(() => ({ unwrap: async () => ({ success: true }) }))
 fireEvent.click(screen.getByText('host_explorer.retry_failed:1'))
 await waitFor(() => expect(mockUpgrade).toHaveBeenCalledTimes(3))
 expect(mockUpgrade).toHaveBeenLastCalledWith({ datakit_id: '2', version: '1.1.0' })
 version = '1.1.0'
 await act(async () => { jest.advanceTimersByTime(5000) })
 expect(screen.getByText('host_explorer.results.verified')).toBeInTheDocument()
})

test('continues verification against the submitted version after the catalogue changes', async () => {
 jest.useFakeTimers()
 let recovered = false
 const verified = jest.fn()
 mockGetByID.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: [{ ...mockHosts[0], id: recovered ? 'new-id' : '1', version: recovered ? '1.1.0' : '1.0.0' }] }) }))
 mockUpgrade.mockImplementation(() => ({ unwrap: async () => ({ success: true }) }))
 const view = render(<BulkHostOperation hosts={[mockHosts[0]]} operation="upgrade" versions={{ v1: '1.1.0' }} onVerified={verified} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:1')
 fireEvent.click(screen.getByRole('checkbox')); fireEvent.click(screen.getByText('host_explorer.execute:1'))
 await screen.findByText('host_explorer.results.pending')
 view.rerender(<BulkHostOperation hosts={[mockHosts[0]]} operation="upgrade" versions={{ v1: '1.2.0' }} onVerified={verified} onClose={jest.fn()} />)
 recovered = true
 await act(async () => { jest.advanceTimersByTime(5000) })
 expect(screen.getByText('host_explorer.results.verified')).toBeInTheDocument()
 expect(verified).toHaveBeenCalledWith(expect.objectContaining({ id: 'new-id', version: '1.1.0' }))
 expect(mockUpgrade).toHaveBeenCalledTimes(1)
})

test('does not treat an accepted restart with unchanged start time as completion', async () => {
 jest.useFakeTimers()
 const verified = jest.fn()
 mockGetByID.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: [mockHosts[0]] }) }))
 mockRestart.mockImplementation(() => ({ unwrap: async () => ({ success: true }) }))
 render(<BulkHostOperation hosts={[mockHosts[0]]} operation="restart" versions={{}} onVerified={verified} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:1')
 fireEvent.click(screen.getByRole('checkbox')); fireEvent.click(screen.getByText('host_explorer.execute:1'))
 await screen.findByText('host_explorer.results.pending')
 await act(async () => { jest.advanceTimersByTime(125000) })
 expect(screen.getByText('host_explorer.results.unconfirmed')).toBeInTheDocument()
 expect(verified).not.toHaveBeenCalled()
 expect(mockRestart).toHaveBeenCalledTimes(1)
})


test('verifies AIX upgrades through the AIX scope without overriding the upgrader release source', async () => {
 jest.useFakeTimers()
 let recovered = false
 const host = { ...mockHosts[0], os: 'aix' }
 mockGetByID.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: [{ ...host, id: recovered ? 'new-aix-id' : host.id, version: recovered ? '1.1.0' : '1.0.0' }] }) }))
 mockUpgrade.mockImplementation(() => ({ unwrap: async () => ({ success: true }) }))
 render(<BulkHostOperation agentType="datakitaix" aixVersion="1.1.0" hosts={[host]} operation="upgrade" versions={{ v1: '9.0.0' }} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:1')
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(screen.getByText('host_explorer.execute:1'))
 await waitFor(() => expect(mockUpgrade).toHaveBeenCalledWith({ datakit_id: '1' }))
 expect(mockRequestURL.mock.calls.every(([url]) => url.startsWith('/api/datakitaix/'))).toBe(true)
 recovered = true
 await act(async () => { jest.advanceTimersByTime(5000) })
 expect(await screen.findByText('host_explorer.results.verified')).toBeInTheDocument()
 expect(mockGetByID).toHaveBeenLastCalledWith({ conn_ids: 'stable-1' })
})


test.each([
 ['datakitaix', '1.2.0', true],
 ['datakitaix', '1.0.0', false],
 ['datakitaix', '0.9.0', false],
 ['datakit', '1.2.0', false],
])('checks %s actual version %s without changing native fixed-target verification', async (agentType, installedVersion, shouldVerify) => {
 jest.useFakeTimers()
 let installed = false
 const host = { ...mockHosts[0], os: agentType === 'datakitaix' ? 'aix' : 'linux' }
 const verified = jest.fn()
 mockGetByID.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: [{ ...host, id: installed ? 'new-id' : '1', version: installed ? installedVersion : '1.0.0' }] }) }))
 mockUpgrade.mockImplementation(() => ({ unwrap: async () => ({ success: true }) }))
 render(<BulkHostOperation agentType={agentType} aixVersion="1.1.0" hosts={[host]} operation="upgrade" versions={{ v1: '1.1.0' }} onVerified={verified} onClose={jest.fn()} />)
 await screen.findByText('host_explorer.execute:1')
 fireEvent.click(screen.getByRole('checkbox'))
 fireEvent.click(screen.getByText('host_explorer.execute:1'))
 await screen.findByText('host_explorer.results.pending')
 expect(mockUpgrade).toHaveBeenCalledWith(agentType === 'datakitaix' ? { datakit_id: '1' } : { datakit_id: '1', version: '1.1.0' })
 installed = true
 await act(async () => { jest.advanceTimersByTime(5000) })
 if (shouldVerify) {
  expect(await screen.findByText('host_explorer.results.verified')).toBeInTheDocument()
  expect(verified).toHaveBeenCalledWith(expect.objectContaining({ version: installedVersion }))
 } else {
  await act(async () => { jest.advanceTimersByTime(121000) })
  expect(await screen.findByText('host_explorer.results.unconfirmed')).toBeInTheDocument()
  expect(verified).not.toHaveBeenCalled()
 }
})
