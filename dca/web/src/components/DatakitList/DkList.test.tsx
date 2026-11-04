// @ts-nocheck
import React from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
jest.mock('@standard-schema/utils', () => ({ SchemaError: class SchemaError extends Error {} }))
const mockDispatch = jest.fn()
const mockAIXVersion = jest.fn()
const mockNavigate = jest.fn()
const mockT = (key, params) => params?.count === undefined ? key : key + ':' + params.count
const mockHost = { id: '1', host_name: 'sbc-one', os: 'linux', arch: 'amd64', status: 'running', version: '1.0', global_host_tags_string: '{"env":"prod","project":"SBC","region":"north"}' }
const mockQuery = jest.fn(() => ({ unwrap: () => Promise.resolve({ success: true, content: { data: [mockHost], pageInfo: { totalCount: 26 } } }) }))
const mockResolve = jest.fn(() => ({ unwrap: () => Promise.resolve({ success: true, content: [mockHost, { ...mockHost, id: '7', host_name: 'sbc-seven' }] }) }))
jest.mock('react-redux', () => ({ useDispatch: () => mockDispatch }))
jest.mock('src/hooks', () => ({ useAppSelector: () => ({ email: 'test@example.com' }) }))
jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => true }))
jest.mock('react-router-dom', () => ({ useNavigate: () => mockNavigate }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: mockT }) }))
jest.mock('src/store/baseApi', () => ({ getMsg: jest.fn() }))
jest.mock('src/helper/helper', () => ({ ...jest.requireActual('src/helper/helper'), alertError: jest.fn() }))
jest.mock('src/pages/Dashboard/Dashboard', () => ({ DashboardContext: require('react').createContext({ currentWorkspace: { uuid: 'workspace-1' }, latestDatakitVersions: {} }), getOSIcon: () => '' }))
jest.mock('src/store/datakitApi', () => ({ useLazyGetDatakitAIXVersionQuery: () => [mockAIXVersion, { currentData: { success: true, content: { version: "1.0.1" } } }], useLazyGetDatakitListQuery: () => [mockQuery, { isFetching: false }], useLazyGetHostSelectionQuery: () => [mockResolve] }))
jest.mock('./HostFilters', () => ({
  ...jest.requireActual('./HostFilters'),
  HostFilters: ({ onChange }) => <button onClick={() => onChange('tag:env', ['prod'])}>filter-prod</button>,
  HostTags: () => <span>tags</span>
}))
jest.mock('./BulkHostOperation', () => ({ BulkHostOperation: ({ hosts }) => <div data-testid="bulk-targets">{hosts.map(host => host.id).join(',')}</div> }))
jest.mock('./BulkCollectorConfig', () => ({ __esModule: true, default: ({ hosts, history }) => <div data-testid="config-targets">{history ? 'history' : hosts.map(host => host.id).join(',')}</div> }))
jest.mock('../DatakitStatus/DatakitStatus', () => () => <span>running</span>)
jest.mock('./AdditionalColumnOptions/AdditionColumnOptions', () => ({ AdditionColumnOptions: () => <span>columns</span> }))
jest.mock('antd', () => {
  const React = require('react')
  return {
    App: { useApp: () => ({ modal: { confirm: jest.fn() } }) },
    Avatar: () => null,
    Button: ({ children, onClick, disabled, ...props }) => <button disabled={disabled} onClick={onClick} aria-label={props['aria-label']}>{children}</button>,
    Dropdown: ({ children, menu }) => <div>{children}{menu.items.map(item => <button key={item.key} disabled={item.disabled} aria-pressed={menu.selectable ? menu.selectedKeys.includes(item.key) : undefined} onClick={() => menu.onClick({ key: item.key })}>{item.label}</button>)}</div>,
    Input: ({ value, onChange, placeholder }) => <input value={value} onChange={onChange} placeholder={placeholder} />,
    Modal: ({ open, children }) => open ? <div>{children}</div> : null,
    Select: () => null, Space: ({ children }) => <div>{children}</div>, Tooltip: ({ children }) => children,
    Tag: ({ children, closable, onClose }) => <span>{children}{closable && <button onClick={onClose}>remove-filter</button>}</span>,
    Table: ({ dataSource, columns, rowSelection, pagination, loading }) => <div data-testid="host-table" aria-busy={loading}>
      {dataSource.map(host => <div key={host.id}><button onClick={() => rowSelection.onChange([host.id])}>select-{host.id}</button>{columns.filter(col => !col.hidden).map(col => <span key={col.key}>{col.render ? col.render(undefined, host) : host[col.dataIndex]}</span>)}</div>)}
      <span data-testid="current-page">{pagination.current}</span>
      <button onClick={() => pagination.onChange(1, 20)}>first-page</button>
      <button onClick={() => pagination.onChange(2, 20)}>next-page</button>
      <button onClick={() => pagination.onChange(3, 20)}>third-page</button>
    </div>
  }
})
const HostExplorer = require('./HostExplorer').default
const { DashboardContext } = require('src/pages/Dashboard/Dashboard')
describe('host selection scope', () => {
  beforeEach(() => {
    jest.clearAllMocks()
    mockQuery.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true, content: { data: [mockHost], pageInfo: { totalCount: 26 } } }) }))
    mockResolve.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true, content: [mockHost, { ...mockHost, id: '7', host_name: 'sbc-seven' }] }) }))
  })
  it('opens collector configuration for explicit selected hosts and history without selecting hosts', async () => {
    const page = render(<HostExplorer />)
    await screen.findByText('select-1')
    fireEvent.click(screen.getByText('select-1'))
    fireEvent.click(screen.getByText('bulk_config.menu'))
    expect(screen.getByTestId('config-targets')).toHaveTextContent('1')
    page.unmount()
    render(<HostExplorer />)
    await screen.findByText('select-1')
    fireEvent.click(screen.getByText('bulk_config.history'))
    expect(screen.getByTestId('config-targets')).toHaveTextContent('history')
  })
  it('resolves filtered IDs and clears them when filters change', async () => {
    render(<HostExplorer />)
    await screen.findByText('select-1')
    fireEvent.click(screen.getByText('filter-prod'))
    await waitFor(() => expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({ filter: '{"relation":"and","items":[{"field":"tag:env","operator":"in","value":["prod"]}]}' })))
    fireEvent.click(screen.getByText('select-1'))
    fireEvent.click(screen.getByText('host_explorer.select_matching:26'))
    await screen.findByText('host_explorer.selected_snapshot:2')
    expect(mockResolve).toHaveBeenCalledWith({ search: '', filter: '{"relation":"and","items":[{"field":"tag:env","operator":"in","value":["prod"]}]}', workspaceUUID: 'workspace-1' })
    fireEvent.click(screen.getAllByText('host_explorer.bulk_restart')[0])
    expect(screen.getByTestId('bulk-targets')).toHaveTextContent('1,7')
    fireEvent.click(screen.getByText('remove-filter'))
    await waitFor(() => expect(screen.queryByText('host_explorer.selected_snapshot:2')).not.toBeInTheDocument())
  })
  it('keeps explicit selected IDs across pages and opens a host with its context', async () => {
    render(<HostExplorer />)
    await screen.findByText('select-1')
    fireEvent.click(screen.getByText('select-1'))
    fireEvent.click(screen.getByText('next-page'))
    await waitFor(() => expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({ pageIndex: 2 })))
    expect(screen.getByText('host_explorer.selected:1')).toBeInTheDocument()
    fireEvent.click(screen.getByText('sbc-one'))
    expect(mockNavigate).toHaveBeenCalledWith('/dashboard/runinfo', { state: { datakit: expect.objectContaining({ id: '1', global_host_tags: { env: 'prod', project: 'SBC', region: 'north' } }) } })
  })
  it('shows the version by default and opens upgrade confirmation for only that host', async () => {
    mockQuery.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true, content: { data: [{ ...mockHost, version: '1.90.0' }], pageInfo: { totalCount: 1 } } }) }))
    render(<DashboardContext.Provider value={{ currentWorkspace: { uuid: 'workspace-1' }, latestDatakitVersions: { v1: '1.94.1', v2: '2.9.0' } }}><HostExplorer /></DashboardContext.Provider>)
    expect(await screen.findByText('1.90.0')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'upgrade sbc-one → 1.94.1' }))
    expect(screen.getByTestId('bulk-targets')).toHaveTextContent('1')
  })
})


describe('server-paginated host rows', () => {
 const hostForPage = page => ({...mockHost,id:String(page),host_name:`host-page-${page}`})
 const responseForPage = page => ({success:true,content:{data:[hostForPage(page)],pageInfo:{pageIndex:page,pageSize:20,totalCount:60}}})
 beforeEach(() => {
  jest.clearAllMocks()
  mockQuery.mockImplementation(params => ({unwrap: () => Promise.resolve(responseForPage(params.pageIndex))}))
 })
 it('requests the new workspace separately and ignores the previous workspace response', async () => {
  let completeOld
  mockQuery.mockImplementation(params => ({ unwrap: () => params.workspaceUUID === 'workspace-1'
    ? new Promise(resolve => { completeOld = resolve })
    : Promise.resolve({ ...responseForPage(1), content: { ...responseForPage(1).content, data: [{ ...hostForPage(1), host_name: 'workspace-two-host' }] } }) }))
  const view = render(<DashboardContext.Provider value={{ currentWorkspace: { uuid: 'workspace-1' }, latestDatakitVersions: {} }}><HostExplorer /></DashboardContext.Provider>)
  await waitFor(() => expect(mockQuery).toHaveBeenCalledWith(expect.objectContaining({ workspaceUUID: 'workspace-1' })))
  view.rerender(<DashboardContext.Provider value={{ currentWorkspace: { uuid: 'workspace-2' }, latestDatakitVersions: {} }}><HostExplorer /></DashboardContext.Provider>)
  await screen.findByText('workspace-two-host')
  expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({ workspaceUUID: 'workspace-2' }))
  await act(async () => completeOld(responseForPage(1)))
  expect(screen.queryByText('host-page-1')).not.toBeInTheDocument()
  expect(screen.getByText('workspace-two-host')).toBeInTheDocument()
 })
 it('does not label old rows as the next page while its response is pending', async () => {
  let finish
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  mockQuery.mockImplementation(params => ({unwrap: () => params.pageIndex === 2 ? new Promise(resolve=>{finish=resolve}) : Promise.resolve(responseForPage(params.pageIndex))}))
  fireEvent.click(screen.getByText('next-page'))
  expect(screen.getByTestId('current-page')).toHaveTextContent('2')
  expect(screen.queryByText('host-page-1')).not.toBeInTheDocument()
  expect(screen.getByTestId('host-table')).toHaveAttribute('aria-busy','true')
  await act(async()=>finish(responseForPage(2)))
  expect(screen.getByText('host-page-2')).toBeInTheDocument()
  expect(screen.getByTestId('host-table')).toHaveAttribute('aria-busy','false')
 })
 it('ignores an older request that arrives after a later page', async () => {
  let finishSecond
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  mockQuery.mockImplementation(params => ({unwrap: () => params.pageIndex === 2 ? new Promise(resolve=>{finishSecond=resolve}) : Promise.resolve(responseForPage(params.pageIndex))}))
  fireEvent.click(screen.getByText('next-page'))
  fireEvent.click(screen.getByText('third-page'))
  await screen.findByText('host-page-3')
  await act(async()=>finishSecond(responseForPage(2)))
  expect(screen.getByText('host-page-3')).toBeInTheDocument()
  expect(screen.queryByText('host-page-2')).not.toBeInTheDocument()
 })
 it('retains the requested page on manual and automatic refresh', async () => {
  jest.useFakeTimers()
  try {
   render(<HostExplorer />)
   await act(async()=>{jest.advanceTimersByTime(300)})
   fireEvent.click(screen.getByText('next-page'))
   await act(async()=>{})
   expect(screen.getByText('host-page-2')).toBeInTheDocument()
   fireEvent.click(screen.getByText('refresh'))
   await act(async()=>{})
   expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:2}))
   await act(async()=>{jest.advanceTimersByTime(30000)})
   expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:2}))
   expect(screen.getByText('host-page-2')).toBeInTheDocument()
  } finally {jest.useRealTimers()}
 })
 it('does not reset a fast page change when the initial search debounce finishes', async () => {
  jest.useFakeTimers()
  try {
   render(<HostExplorer />)
   await act(async()=>{})
   fireEvent.click(screen.getByText('next-page'))
   await act(async()=>{})
   expect(screen.getByText('host-page-2')).toBeInTheDocument()
   await act(async()=>{jest.advanceTimersByTime(300)})
   expect(screen.getByTestId('current-page')).toHaveTextContent('2')
   expect(screen.getByText('host-page-2')).toBeInTheDocument()
  } finally {jest.useRealTimers()}
 })
 it('resets to the first page only after the search term changes', async () => {
  jest.useFakeTimers()
  try {
   render(<HostExplorer />)
   await act(async()=>{})
   fireEvent.click(screen.getByText('next-page'))
   await act(async()=>{})
   fireEvent.change(screen.getByPlaceholderText('search_host_ip'), {target:{value:'gateway'}})
   await act(async()=>{jest.advanceTimersByTime(300)})
   expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:1,search:'gateway'}))
   expect(screen.getByTestId('current-page')).toHaveTextContent('1')
  } finally {jest.useRealTimers()}
 })
 it('sorts globally, resets the page and selection, and preserves sorting on later pages', async () => {
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  fireEvent.click(screen.getByText('select-1'))
  fireEvent.click(screen.getByText('next-page'))
  await screen.findByText('host-page-2')
  fireEvent.click(screen.getByText('host_explorer.sort_name_asc'))
  await screen.findByText('host-page-1')
  expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:1,sortBy:'host_name',sortOrder:'asc'}))
  expect(screen.queryByText('host_explorer.selected:1')).not.toBeInTheDocument()
  fireEvent.click(screen.getByText('host_explorer.sort_name_desc'))
  await waitFor(()=>expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:1,sortBy:'host_name',sortOrder:'desc'})))
  fireEvent.click(screen.getByText('next-page'))
  await screen.findByText('host-page-2')
  expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({pageIndex:2,sortBy:'host_name',sortOrder:'desc'}))
 })
 it.each([
  ['sort_name_asc', 'host_name', 'asc'],
  ['sort_name_desc', 'host_name', 'desc'],
  ['sort_updated_desc', 'updated_at', 'desc'],
  ['sort_updated_asc', 'updated_at', 'asc'],
  ['sort_registered_desc', 'id', 'desc'],
  ['sort_registered_asc', 'id', 'asc'],
 ])('maps menu option %s to server sorting and highlights it', async (label, sortBy, sortOrder) => {
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  expect(screen.getAllByLabelText('host_explorer.sort_menu')).toHaveLength(1)
  fireEvent.click(screen.getByText('host_explorer.' + label))
  await waitFor(() => expect(mockQuery).toHaveBeenLastCalledWith(expect.objectContaining({sortBy, sortOrder})))
  expect(screen.getByText('host_explorer.' + label)).toHaveAttribute('aria-pressed','true')
 })
 it('rejects a response for page one when page two was requested', async () => {
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  mockQuery.mockImplementation(()=>({unwrap:()=>Promise.resolve(responseForPage(1))}))
  fireEvent.click(screen.getByText('next-page'))
  await screen.findByRole('alert')
  expect(screen.queryByText('host-page-1')).not.toBeInTheDocument()
  expect(screen.getByTestId('current-page')).toHaveTextContent('2')
 })
 it.each(['invalid regular expression', new Error('invalid regular expression'), { errorCode: 'params.filter.invalid_regex' }, { message: 'invalid regular expression' }])('reports invalid regex as a filter error and recovers after a successful query (%p)', async error => {
  render(<HostExplorer />)
  await screen.findByText('host-page-1')
  mockQuery.mockImplementation(() => ({ unwrap: () => Promise.reject(error) }))
  fireEvent.click(screen.getByText('next-page'))
  expect(await screen.findByRole('alert')).toHaveTextContent('api.params.filter.invalid_regex')
  expect(screen.queryByText('network_error')).not.toBeInTheDocument()
  expect(screen.queryByText('host-page-1')).not.toBeInTheDocument()
  mockQuery.mockImplementation(params => ({ unwrap: () => Promise.resolve(responseForPage(params.pageIndex)) }))
  fireEvent.click(screen.getByText('first-page'))
  await screen.findByText('host-page-1')
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
 })
 it('retains network feedback for a transport failure', async () => {
  mockQuery.mockImplementation(() => ({ unwrap: () => Promise.reject(new Error('Failed to fetch')) }))
  render(<HostExplorer />)
  expect(await screen.findByRole('alert')).toHaveTextContent('network_error')
  expect(screen.queryByText('api.params.filter.invalid_regex')).not.toBeInTheDocument()
 })
 it('recognizes the error serialized by a real RTK Query request', async () => {
  const { createApi } = jest.requireActual('@reduxjs/toolkit/query')
  const { configureStore } = require('@reduxjs/toolkit')
  const api = createApi({
   reducerPath: 'regexErrorRegression',
   baseQuery: async () => Promise.reject('invalid regular expression'),
   endpoints: builder => ({ list: builder.query({ query: () => '/api/datakit/list' }) })
  })
  const store = configureStore({ reducer: { [api.reducerPath]: api.reducer }, middleware: getDefault => getDefault().concat(api.middleware) })
  const log = jest.spyOn(console, 'error').mockImplementation(() => {})
  try {
   mockQuery.mockImplementation(() => store.dispatch(api.endpoints.list.initiate(undefined, { forceRefetch: true })))
   render(<HostExplorer />)
   expect(await screen.findByRole('alert')).toHaveTextContent('api.params.filter.invalid_regex')
   expect(screen.queryByText('network_error')).not.toBeInTheDocument()
  } finally {
   store.dispatch(api.util.resetApiState())
   log.mockRestore()
  }
 })
})


describe('AIX host explorer isolation', () => {
  const aix = { ...mockHost, id: 'aix-1', host_name: 'aix-host', os: 'aix', arch: 'ppc64', version: '1.0.0', workspace_uuid: 'workspace-1' }
  beforeEach(() => {
    jest.clearAllMocks()
    mockQuery.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: {
      data: [mockHost, aix, { ...aix, id: 'other', host_name: 'other-workspace', workspace_uuid: 'workspace-2' }],
      hasAIX: true, pageInfo: { totalCount: 26 }
    } }) }))
  })
  it('uses AIX queries, state, management route and selected-host operations', async () => {
    render(<HostExplorer agentType="datakitaix" />)
    await screen.findByText('aix-host')
    expect(screen.queryByText('bulk_config.menu')).not.toBeInTheDocument()
    expect(screen.queryByText('bulk_config.profile_menu')).not.toBeInTheDocument()
    expect(screen.queryByText('bulk_config.history')).not.toBeInTheDocument()
    expect(mockQuery).toHaveBeenCalledWith(expect.objectContaining({ agentType: 'datakitaix', workspaceUUID: 'workspace-1' }))
    expect(mockAIXVersion).toHaveBeenCalled()
    expect(screen.queryByText('sbc-one')).not.toBeInTheDocument()
    expect(screen.queryByText('other-workspace')).not.toBeInTheDocument()
    expect(mockDispatch).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('management'))
    expect(mockNavigate).toHaveBeenCalledWith('/dashboard/aix/aix-1/config')
    fireEvent.click(screen.getByText('select-aix-1'))
    expect(screen.queryByText('host_explorer.select_matching:26')).not.toBeInTheDocument()
    fireEvent.click(screen.getAllByText('host_explorer.bulk_restart')[0])
    expect(screen.getByTestId('bulk-targets')).toHaveTextContent('aix-1')
    expect(mockResolve).not.toHaveBeenCalled()
  })
  it('keeps the native list and version source separate while exposing the workspace AIX entry', async () => {
    render(<HostExplorer />)
    await screen.findByText('sbc-one')
    expect(screen.queryByText('aix-host')).not.toBeInTheDocument()
    expect(mockAIXVersion).not.toHaveBeenCalled()
    expect(mockDispatch).toHaveBeenCalledWith(expect.objectContaining({ type: 'datakit/update', payload: [expect.objectContaining({ id: '1' })] }))
    fireEvent.click(screen.getByText('DataKit AIX'))
    expect(mockNavigate).toHaveBeenCalledWith('/dashboard/aix')
  })
  it('shows the AIX entry even when the current native page is empty', async () => {
    mockQuery.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: { data: [], hasAIX: true, pageInfo: { totalCount: 0 } } }) }))
    render(<HostExplorer />)
    expect(await screen.findByText('DataKit AIX')).toBeInTheDocument()
  })
})
