import React from 'react'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { FacetValues, HostCondition, HostFilters } from './HostFilters'

const mockRequest = jest.fn()
let mockChinese = false
jest.mock('src/store/datakitApi', () => ({ useLazyGetHostFacetsQuery: () => [mockRequest, { isFetching: false }] }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => mockChinese
  ? key.split('.').reduce((value: any, part) => value?.[part], require('../../i18n/locales/zh-CN/translation.json')) || key : key }) }))
jest.mock('antd', () => ({
  Button: ({ children, onClick, disabled, ...props }: any) => <button disabled={disabled} onClick={onClick} aria-label={props['aria-label']}>{children}</button>,
  Checkbox: ({ checked, onChange, ...props }: any) => <input type="checkbox" checked={checked} onChange={onChange} aria-label={props['aria-label']} />,
  Collapse: ({ items, defaultActiveKey = [] }: any) => {
    const React: typeof import('react') = require('react')
    const [active, setActive] = React.useState<string[]>(defaultActiveKey)
    return <div>{items.map((item: any) => <div key={item.key}>
      <button aria-expanded={active.includes(item.key)} onClick={() => setActive(active.includes(item.key) ? active.filter(key => key !== item.key) : [...active, item.key])}>{item.label}</button>
      {active.includes(item.key) && item.children}
    </div>)}</div>
  },
  Empty: Object.assign(() => <div />, { PRESENTED_IMAGE_SIMPLE: '' }),
  Input: ({ value, onChange, placeholder }: any) => <input value={value} onChange={onChange} placeholder={placeholder} />,
  Modal: ({ open, children, onOk }: any) => open ? <div role="dialog">{children}<button onClick={onOk}>save-fields</button></div> : null,
  Spin: () => <div />,
  Tooltip: ({ children }: any) => children,
}))

const conditions: HostCondition[] = [
  { field: 'host_name', operator: 'in', value: ['sbc-active-03'] },
  { field: 'tag:env', operator: 'in', value: ['prod'] },
  { field: 'os', operator: 'in', value: ['linux'] },
]
const response = (count = 4) => ({ success: true, content: { items: [{ value: 'snmp', count }], hasMore: false } })
const advance = async () => { await act(async () => { jest.advanceTimersByTime(250) }) }

beforeEach(() => {
  mockChinese = false
  jest.useFakeTimers()
  mockRequest.mockReset()
  mockRequest.mockImplementation(() => ({ unwrap: async () => response(), abort: jest.fn() }))
})
afterEach(() => { jest.useRealTimers(); localStorage.clear() })

it('shows unknown collector coverage and refreshes when legacy inventories arrive', async () => {
  let ready = false
  mockRequest.mockImplementation(() => ({ unwrap: async () => ready ? response() : ({ success: true, content: { items: [], hasMore: false, inventory_unknown_count: 2 } }), abort: jest.fn() }))
  const view = render(<FacetValues field="collectors" search="" conditions={[]} onChange={() => {}} />)
  await advance()
  expect(screen.getByRole('status')).toHaveTextContent('host_explorer.inventory_pending')
  expect(screen.queryByText('no_data')).not.toBeInTheDocument()
  ready = true
  await act(async () => { jest.advanceTimersByTime(3000) })
  expect(screen.getByText('snmp')).toBeInTheDocument()
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  view.unmount()
  const calls = mockRequest.mock.calls.length
  await act(async () => { jest.advanceTimersByTime(30000) })
  expect(mockRequest).toHaveBeenCalledTimes(calls)
})

it.each(['and', 'or'])('uses %s for three combined facet conditions', async (relation) => {
  render(<FacetValues field="collectors" search="sbc" conditions={conditions} relation={relation} onChange={() => {}} />)
  await advance()
  const params = mockRequest.mock.calls[0][0]
  expect(params.search).toBe('sbc')
  expect(JSON.parse(params.filter)).toEqual({ relation, items: conditions })
  expect(screen.getByText('snmp')).toBeInTheDocument()
})

it('passes the selected relation through every sidebar facet', async () => {
  render(<HostFilters search="sbc" conditions={conditions} relation="or" storageKey="test-facets" onChange={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'host_explorer.fields.collectors' }))
  fireEvent.click(screen.getByRole('button', { name: 'env' }))
  await advance()
  const facets = mockRequest.mock.calls.map(([params]) => params).filter(params => params.field)
  expect(facets.some(params => params.field === 'collectors')).toBe(true)
  expect(facets.length).toBeGreaterThan(1)
  facets.forEach(params => expect(JSON.parse(params.filter)).toEqual({ relation: 'or', items: conditions.filter(item => item.field !== params.field) }))
})

it('starts with collapsed fields and loads values only when expanded', async () => {
  render(<HostFilters search="" conditions={[]} storageKey="test-facets" onChange={() => {}} />)
  await advance()
  expect(screen.getByRole('button', { name: 'env' })).toHaveAttribute('aria-expanded', 'false')
  expect(mockRequest.mock.calls.some(([params]) => params.field)).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'env' }))
  await advance()
  expect(mockRequest).toHaveBeenCalledWith(expect.objectContaining({ field: 'tag:env' }))
  expect(screen.getByText('snmp')).toBeInTheDocument()
})

it('refreshes candidates when only the relation changes and ignores the obsolete response', async () => {
  let finishOR!: (result: ReturnType<typeof response>) => void
  mockRequest.mockImplementation(params => ({
    unwrap: () => JSON.parse(params.filter).relation === 'or'
      ? new Promise(resolve => { finishOR = resolve }) : Promise.resolve(response(1)),
    abort: jest.fn(),
  }))
  const view = render(<FacetValues field="collectors" search="" conditions={conditions} relation="or" onChange={() => {}} />)
  await advance()
  view.rerender(<FacetValues field="collectors" search="" conditions={conditions} relation="and" onChange={() => {}} />)
  await advance()
  expect(screen.getByText('1')).toBeInTheDocument()
  await act(async () => finishOR(response(4)))
  expect(screen.queryByText('4')).not.toBeInTheDocument()
  expect(screen.getByText('1')).toBeInTheDocument()
})

it('scopes sidebar field and value requests to the workspace', async () => {
  render(<HostFilters workspaceUUID="workspace-B" search="" conditions={[]} storageKey="workspace-B-fields" onChange={() => {}} />)
  await advance()
  expect(mockRequest).toHaveBeenCalled()
  mockRequest.mock.calls.forEach(([params]) => expect(params.workspaceUUID).toBe('workspace-B'))
})

it('can find and repin an empty default field after reopening field management', async () => {
  mockRequest.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: { items: [], hasMore: false } }), abort: jest.fn() }))
  render(<HostFilters search="" conditions={[]} storageKey="test-facets" onChange={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'host_explorer.manage_fields' }))
  let dialog = within(screen.getByRole('dialog'))
  fireEvent.click(within(dialog.getByText('team').parentElement!).getByRole('button'))
  fireEvent.click(dialog.getByText('save-fields'))
  expect(screen.queryByRole('button', { name: 'team' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'host_explorer.manage_fields' }))
  dialog = within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByPlaceholderText('host_explorer.search_fields'), { target: { value: 'team' } })
  await advance()
  const pin = within(dialog.getByText('team').parentElement!).getByRole('button')
  expect(pin).toHaveAccessibleName('host_explorer.pin')
  fireEvent.click(pin)
  fireEvent.click(dialog.getByText('save-fields'))
  expect(screen.getByRole('button', { name: 'team' })).toBeInTheDocument()
  expect(JSON.parse(localStorage.getItem('test-facets')!)).toContain('tag:team')
})

it.each([['采集器', 'collectors'], ['操作系统', 'os']])('finds %s by both its Chinese label and internal name', async (label, key) => {
  mockChinese = true
  mockRequest.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: { items: [], hasMore: false } }), abort: jest.fn() }))
  render(<HostFilters search="" conditions={[]} storageKey="test-facets" onChange={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: '管理快捷筛选' }))
  const dialog = within(screen.getByRole('dialog'))
  const search = dialog.getByPlaceholderText('搜索字段 / 标签键')
  fireEvent.change(search, { target: { value: label } })
  await advance()
  expect(dialog.getByText(label)).toBeInTheDocument()
  fireEvent.change(search, { target: { value: key } })
  await advance()
  expect(dialog.getByText(label)).toBeInTheDocument()
})

it('uses checkboxes for multiple values and text buttons for selecting only one value', async () => {
  const onChange = jest.fn()
  mockRequest.mockImplementation(() => ({ unwrap: async () => ({ success: true, content: { items: [{ value: 'cpu', count: 2 }, { value: 'snmp', count: 1 }], hasMore: false } }), abort: jest.fn() }))
  const selected: HostCondition[] = [{ field: 'collectors', operator: 'in', value: ['cpu'] }]
  render(<FacetValues field="collectors" search="" conditions={selected} onChange={onChange} />)
  await advance()
  fireEvent.click(screen.getAllByRole('checkbox')[1])
  expect(onChange).toHaveBeenLastCalledWith('collectors', ['cpu', 'snmp'])
  fireEvent.click(screen.getByRole('button', { name: 'snmp' }))
  expect(onChange).toHaveBeenLastCalledWith('collectors', ['snmp'])
  fireEvent.click(screen.getAllByRole('checkbox')[0])
  expect(onChange).toHaveBeenLastCalledWith('collectors', [])
})

it('keeps candidates mounted through selection and refresh, preserving their order', async () => {
  const initial = { success: true, content: { items: [{ value: 'cpu', count: 2 }, { value: 'snmp', count: 1 }], hasMore: false } }
  mockRequest.mockImplementation(() => ({ unwrap: async () => initial, abort: jest.fn() }))
  const view = render(<FacetValues field="collectors" search="" conditions={[]} onChange={() => {}} />)
  expect(screen.queryByText('no_data')).not.toBeInTheDocument()
  await advance()
  const cpu = screen.getByRole('button', { name: 'cpu' })
  const selected: HostCondition[] = [{ field: 'collectors', operator: 'in', value: ['snmp'] }]
  view.rerender(<FacetValues field="collectors" search="" conditions={selected} onChange={() => {}} />)
  await advance()
  expect(mockRequest).toHaveBeenCalledTimes(1)
  let finish!: (result: typeof initial) => void
  mockRequest.mockImplementation(() => ({ unwrap: () => new Promise(resolve => { finish = resolve }), abort: jest.fn() }))
  view.rerender(<FacetValues field="collectors" search="" conditions={selected} revision={1} onChange={() => {}} />)
  expect(cpu).toBeInTheDocument()
  await advance()
  expect(cpu).toBeInTheDocument()
  expect(screen.queryByText('no_data')).not.toBeInTheDocument()
  await act(async () => finish({ success: true, content: { items: [{ value: 'snmp', count: 3 }, { value: 'cpu', count: 1 }], hasMore: false } }))
  expect(screen.getByRole('button', { name: 'cpu' })).toBe(cpu)
  expect(screen.getAllByRole('checkbox').map(input => (input as HTMLInputElement).checked)).toEqual([false, true])
  expect(Array.from(cpu.parentElement!.parentElement!.querySelectorAll('.facet-value-label')).map(node => node.textContent)).toEqual(['cpu', 'snmp'])
})

it('preserves loaded pages during a background refresh', async () => {
  mockRequest.mockImplementation(params => ({ unwrap: async () => ({ success: true, content: { items: [{ value: params.offset ? 'snmp' : 'cpu', count: 1 }], hasMore: !params.offset } }), abort: jest.fn() }))
  const view = render(<FacetValues field="collectors" search="" conditions={[]} onChange={() => {}} />)
  await advance()
  fireEvent.click(screen.getByText('host_explorer.load_more'))
  await act(async () => {})
  expect(screen.getByText('snmp')).toBeInTheDocument()
  view.rerender(<FacetValues field="collectors" search="" conditions={[]} revision={1} onChange={() => {}} />)
  await advance()
  expect(screen.getByText('cpu')).toBeInTheDocument()
  expect(screen.getByText('snmp')).toBeInTheDocument()
  expect(mockRequest.mock.calls.slice(-2).map(([params]) => params.offset)).toEqual([0, 1])
})

it('clears old workspace candidates and ignores a late response', async () => {
  let finish!: (result: ReturnType<typeof response>) => void
  mockRequest.mockImplementation(params => ({ unwrap: () => params.workspaceUUID === 'A' ? new Promise(resolve => { finish = resolve }) : Promise.resolve({ success: true, content: { items: [{ value: 'private-B', count: 1 }], hasMore: false } }), abort: jest.fn() }))
  const view = render(<FacetValues workspaceUUID="A" field="collectors" search="" conditions={[]} onChange={() => {}} />)
  await advance()
  view.rerender(<FacetValues workspaceUUID="B" field="collectors" search="" conditions={[]} onChange={() => {}} />)
  await advance()
  await act(async () => finish(response()))
  expect(screen.queryByText('snmp')).not.toBeInTheDocument()
  expect(screen.getByText('private-B')).toBeInTheDocument()
})
