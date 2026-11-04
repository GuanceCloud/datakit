// @ts-nocheck
import React from 'react'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { TextEncoder } from 'util'
import { BulkConfigError, ReviewContentCache } from 'src/api/bulkConfig'
const mockRequest = jest.fn()
const mockRead = jest.fn()
const mockCatalog = jest.fn()
const mockProfileCatalog = jest.fn()
const mockProfileRead = jest.fn()
const mockProfileValidate = jest.fn()
const mockProfileTemplate = jest.fn()
const mockT = key => key
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: mockT }) }))
jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => true }))
jest.mock('src/api/bulkConfig', () => ({ ...jest.requireActual('src/api/bulkConfig'), configRequest: (...args) => mockRequest(...args), readCollectorConfig: (...args) => mockRead(...args), readCollectorCatalog: (...args) => mockCatalog(...args), readSNMPProfileCatalog: (...args) => mockProfileCatalog(...args), readSNMPProfile: (...args) => mockProfileRead(...args), readSNMPProfileTemplate: (...args) => mockProfileTemplate(...args), validateSNMPProfile: (...args) => mockProfileValidate(...args) }))
jest.mock('../DCAEditor/DCAEditor', () => ({ __esModule: true, default: ({ value, setValue, ariaLabel }) => <textarea aria-label={ariaLabel} value={value} onChange={event => setValue(event.target.value)} /> }))
jest.mock('antd', () => {
  const Text = ({ children }) => <span>{children}</span>
  const Form = ({ children }) => <div>{children}</div>
  Form.Item = ({ children, label }) => <label>{label}{children}</label>
  const Radio = ({ value, children }) => <label><input type="radio" value={value} />{children}</label>
  Radio.Group = ({ children, onChange }) => <div onChange={onChange}>{children}</div>
  return {
    Modal: ({ children, footer }) => <div>{children}{footer}</div>, Space: Text, Tag: Text, Form, Radio,
    Progress: ({ percent, success }) => <div role="progressbar" aria-valuenow={percent} data-success={success.percent} />,
    Tabs: ({ items, onChange }) => <div>{items.map(item => <button key={item.key} onClick={() => onChange(item.key)}>{item.label}</button>)}</div>,
    Typography: { Text, Title: Text, Paragraph: Text }, Steps: () => null,
    Alert: ({ message, description, action }) => <div>{message}{description}{action}</div>,
    Descriptions: ({ items }) => <div>{items.map(item => <span key={item.key}>{item.children}</span>)}</div>,
    Button: ({ children, disabled, onClick }) => <button disabled={disabled} onClick={onClick}>{children}</button>,
    Input: props => <input {...props} />,
    Select: ({ value, onChange, options, ...props }) => <select aria-label={props['aria-label']} value={value} onChange={event => onChange(event.target.value)}>{options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select>,
    Checkbox: ({ checked, disabled, onChange, children }) => <label><input type="checkbox" checked={checked} disabled={disabled} onChange={onChange} />{children}</label>,
    Table: ({ dataSource, columns, loading, locale }) => <div role="table" aria-busy={!!loading}>{!dataSource.length && locale?.emptyText}{dataSource.map((row, index) => <div key={index}>{columns.map((column, col) => <span key={col}>{column.render ? column.render(undefined, row) : row[column.dataIndex]}</span>)}</div>)}</div>,
  }
})
const BulkCollectorConfig = require('./BulkCollectorConfig').default
const hosts = [{ id: 'row-1', conn_id: 'node-1', host_name: 'one' }, { id: 'row-2', conn_id: 'node-2', host_name: 'two' }]
const desired = '[[inputs.cpu]]\n  interval = "15s"\n'
beforeEach(() => {
  jest.clearAllMocks()
  global.TextEncoder = TextEncoder
  Object.defineProperty(global, 'crypto', { value: require('crypto').webcrypto, configurable: true })
  mockCatalog.mockImplementation(host => Promise.resolve({ host_id: host, host_name: host, collectors: [{ name: 'cpu', files: ['actual-cpu.conf', 'secondary.conf'], sample_config: '[[inputs.cpu]]' }, { name: 'mem', files: [], sample_config: '[[inputs.mem]]' }] }))
  mockProfileCatalog.mockImplementation(host => Promise.resolve({ host_id: host, host_name: host, profile_templates: ['cisco.yaml', 'huawei.yaml'], collectors: [{ name: 'snmp', files: ['router.yaml'], sample_config: 'extends: [generic-router.yaml]\nsysobjectid: "1.2.3"\n' }] }))
  mockProfileTemplate.mockImplementation((_, file) => Promise.resolve({ content: 'device: {vendor: ' + file + '}\n', revision: 'b'.repeat(64) }))
  mockProfileRead.mockResolvedValue({ content: 'sysobjectid: "1.2.3"\ndevice: {vendor: old}\n', revision: 'a'.repeat(64) })
  mockProfileValidate.mockResolvedValue(undefined)
  mockRead.mockImplementation(host => Promise.resolve({ content: '[[inputs.cpu]]', revision: host === 'node-1' ? 'a'.repeat(64) : 'b'.repeat(64) }))
  mockRequest.mockImplementation((path, options) => Promise.resolve(options?.method === 'POST' ? { id: 'task-1', state: 'active' } :
    path.endsWith('/task-1') ? { task: { id: 'task-1', state: 'completed' }, operation: 'update', input: 'cpu', file_name: 'actual-cpu.conf', apply: 'save', counts: [{ state: 'succeeded', count: 2 }] } : []))
})
async function review() {
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.content'), { target: { value: desired } })
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
}
test('submits stable node identities with each reviewed revision and guards confirmation', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await review()
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ method: 'POST', key: expect.any(String), body: expect.objectContaining({ content: desired, targets: [{ host_id: 'node-1', revision: 'a'.repeat(64) }, { host_id: 'node-2', revision: 'b'.repeat(64) }] }) })))
})
test('requires explicit removal of unreadable targets and does not silently skip them', async () => {
  mockRead.mockImplementation(host => host === 'node-2' ? Promise.reject(new BulkConfigError('datakit.unavailable', 'offline')) : Promise.resolve({ content: '[[inputs.cpu]]', revision: 'a'.repeat(64) }))
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await review()
  expect(screen.getByRole('checkbox')).toBeDisabled()
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  fireEvent.click(screen.getByText('bulk_config.remove_blocked'))
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ targets: [{ host_id: 'node-1', revision: 'a'.repeat(64) }] }) })))
})
test('reuses idempotency key after an uncertain submission instead of creating a duplicate', async () => {
  let attempt = 0
  mockRequest.mockImplementation((path, options) => {
    if (options?.method === 'POST') { attempt++; return attempt === 1 ? Promise.reject(new TypeError('network')) : Promise.resolve({ id: 'task-1', state: 'active' }) }
    return Promise.resolve(path.endsWith('/task-1') ? { task: { id: 'task-1', state: 'completed' }, counts: [] } : [])
  })
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await review()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await screen.findByText('bulk_config.network_error')
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest.mock.calls.filter(([, opt]) => opt?.method === 'POST')).toHaveLength(2))
  const posts = mockRequest.mock.calls.filter(([, opt]) => opt?.method === 'POST')
  expect(posts[0][1].key).toBe(posts[1][1].key)
})
test('deletion needs both acknowledgement and the exact filename', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.operation'), { target: { value: 'delete' } })
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
  fireEvent.click(screen.getByRole('checkbox'))
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  fireEvent.change(screen.getByLabelText('bulk_config.delete_confirm'), { target: { value: 'wrong.conf' } })
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  fireEvent.change(screen.getByLabelText('bulk_config.delete_confirm'), { target: { value: 'actual-cpu.conf' } })
  expect(screen.getByText('bulk_config.submit')).toBeEnabled()
})

test('finished conflicts show the apply stage as skipped and retain the desired draft for a reviewed retry', async () => {
  mockRequest.mockImplementation((path, options) => Promise.resolve(options?.method === 'POST' ? { id: 'task-1', state: 'active' } :
    path.includes('/targets?') ? [{ host_id: 'node-2', state: 'failed', config_status: 'failed', apply_status: 'pending', error_code: 'collector.config.conflict' }] :
    { task: { id: 'task-1', state: 'completed' }, operation: 'update', input: 'cpu', file_name: 'actual-cpu.conf', apply: 'save', counts: [{ state: 'failed', count: 1 }] }))
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await review()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await screen.findByText('bulk_config.states.skipped')
  expect(screen.queryByText('bulk_config.states.pending')).not.toBeInTheDocument()
  fireEvent.click(screen.getByText('bulk_config.retry'))
  await waitFor(() => expect(screen.getByLabelText('bulk_config.content')).toHaveValue(desired))
  expect(screen.queryByText('one')).not.toBeInTheDocument()
  expect(screen.getByLabelText('bulk_config.source')).toHaveValue('node-2')
})

test('fresh opening selects an actual file and loads it without guessing cpu.conf', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByLabelText('bulk_config.content')).toHaveValue('[[inputs.cpu]]'))
  expect(screen.getByLabelText('bulk_config.input')).toHaveValue('cpu')
  expect(screen.getByLabelText('bulk_config.file')).toHaveValue('actual-cpu.conf')
  expect(mockRead).toHaveBeenCalledWith('node-1', 'cpu', 'actual-cpu.conf', expect.any(AbortSignal))
  expect(mockRead.mock.calls.some(([, , file]) => file === 'cpu.conf')).toBe(false)
})

test('selecting another existing file automatically reads its configuration', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.file'), { target: { value: 'secondary.conf' } })
  await waitFor(() => expect(mockRead).toHaveBeenCalledWith('node-1', 'cpu', 'secondary.conf', expect.any(AbortSignal)))
})

test('removing the reference host after a precheck failure preserves the reviewed configuration', async () => {
  let referenceReads = 0
  mockRead.mockImplementation(host => {
    if (host === 'node-1' && ++referenceReads > 1) return Promise.reject(new BulkConfigError('datakit.unavailable', 'offline'))
    return Promise.resolve({ content: '[[inputs.cpu]]', revision: 'b'.repeat(64) })
  })
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await review()
  fireEvent.click(screen.getByText('bulk_config.remove_blocked'))
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ content: desired, targets: [{ host_id: 'node-2', revision: 'b'.repeat(64) }] }) })))
})

test('a deleted file leaves an empty editor with precheck disabled rather than a TOML error', async () => {
  mockRead.mockRejectedValue(new BulkConfigError('collector.config.not_found', 'missing'))
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await screen.findByText('bulk_config.errors.collector.config.not_found')
  expect(screen.getByLabelText('bulk_config.content')).toHaveValue('')
  expect(screen.getByText('bulk_config.precheck')).toBeDisabled()
  expect(screen.queryByText('bulk_config.content_syntax')).not.toBeInTheDocument()
})

test('empty drafts disable precheck and invalid syntax has a specific error', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.content'), { target: { value: '' } })
  expect(screen.getByText('bulk_config.precheck')).toBeDisabled()
  expect(screen.getByText('bulk_config.content_empty')).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('bulk_config.content'), { target: { value: '[[inputs.cpu' } })
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.errors.content.syntax')
})

test('creating from a template needs no existing file and preserves edits when renaming', async () => {
  render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.operation'), { target: { value: 'create' } })
  fireEvent.change(screen.getByLabelText('bulk_config.input'), { target: { value: 'mem' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.content')).toHaveValue('[[inputs.mem]]'))
  fireEvent.change(screen.getByLabelText('bulk_config.content'), { target: { value: '[[inputs.mem]]\ninterval="5s"' } })
  fireEvent.change(screen.getByLabelText('bulk_config.file'), { target: { value: 'custom-mem.conf' } })
  expect(screen.getByLabelText('bulk_config.content')).toHaveValue('[[inputs.mem]]\ninterval="5s"')
})

test('history groups are requested before pagination and have no duplicate task navigation', async () => {
  mockRequest.mockResolvedValue(Array.from({ length: 20 }, (_, index) => ({ task: { id: 'batch-' + index, state: 'paused', created_at: 1 }, operation: 'update', input: 'cpu', file_name: 'cpu.conf', apply: 'save', counts: [{ state: 'queued', count: 3 }] })))
  render(<BulkCollectorConfig hosts={[]} history onClose={jest.fn()} />)
  await screen.findByText('batch-0')
  expect(screen.queryByRole('button', { name: 'bulk_config.history' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByText('bulk_config.next'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks?limit=20&offset=20', expect.anything()))
  await waitFor(() => expect(screen.getByText('bulk_config.refresh_tasks')).toBeEnabled())
  fireEvent.click(screen.getByText('bulk_config.groups.paused'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks?limit=20&offset=0&state=paused', expect.anything()))
})

test('finished progress distinguishes processed targets from successful targets', async () => {
  mockRequest.mockResolvedValue([{ task: { id: 'mixed-batch', state: 'completed', created_at: 1 }, operation: 'update', input: 'cpu', file_name: 'cpu.conf', apply: 'reload', counts: [{ state: 'succeeded', count: 2 }, { state: 'failed', count: 1 }, { state: 'unconfirmed', count: 1 }] }])
  render(<BulkCollectorConfig hosts={[]} history onClose={jest.fn()} />)
  const progress = await screen.findByRole('progressbar')
  expect(progress).toHaveAttribute('aria-valuenow', '100')
  expect(progress).toHaveAttribute('data-success', '50')
})

test('profile updates validate each host inheritance and only submit reviewed custom YAML targets', async () => {
  mockProfileValidate.mockImplementation(host => host === 'node-2' ? Promise.reject(new BulkConfigError('snmp.profile.validation.failed', 'missing inherited profile')) : Promise.resolve())
  render(<BulkCollectorConfig hosts={hosts} profile onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByLabelText('bulk_config.profile_content')).toHaveValue('sysobjectid: "1.2.3"\ndevice: {vendor: old}\n'))
  const yaml = 'sysobjectid: "1.2.3"\ndevice: {vendor: desired}\n'
  fireEvent.change(screen.getByLabelText('bulk_config.profile_content'), { target: { value: yaml } })
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.errors.snmp.profile.validation.failed')
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  expect(mockProfileValidate).toHaveBeenCalledWith('node-2', 'update', 'router.yaml', yaml, expect.any(AbortSignal))
  fireEvent.click(screen.getByText('bulk_config.remove_blocked'))
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ method: 'POST', body: expect.objectContaining({ resource: 'snmp_profile', operation: 'update', input: 'snmp', file_name: 'router.yaml', content: yaml, targets: [{ host_id: 'node-1', revision: 'a'.repeat(64) }] }) })))
  expect(mockRead).not.toHaveBeenCalled()
})

test('profile creation uses YAML templates and treats missing files as expected before per-host validation', async () => {
  mockProfileCatalog.mockImplementation(host => Promise.resolve({ host_id: host, collectors: [{ name: 'snmp', files: [], sample_config: 'sysobjectid: "1.2.3"\n' }] }))
  mockProfileRead.mockRejectedValue(new BulkConfigError('snmp.profile.not_found', 'missing'))
  render(<BulkCollectorConfig hosts={hosts} profile onClose={jest.fn()} />)
  await waitFor(() => expect(mockProfileCatalog).toHaveBeenCalled())
  fireEvent.change(screen.getByLabelText('bulk_config.operation'), { target: { value: 'create' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.file')).toHaveValue('snmp-profile-batch.yaml'))
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
  expect(mockProfileValidate).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ resource: 'snmp_profile', operation: 'create', content: 'sysobjectid: "1.2.3"\n' }) })))
})

test('profile deletion prechecks dependencies and requires exact YAML filename confirmation', async () => {
  render(<BulkCollectorConfig hosts={hosts} profile onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByLabelText('bulk_config.file')).toHaveValue('router.yaml'))
  fireEvent.change(screen.getByLabelText('bulk_config.operation'), { target: { value: 'delete' } })
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
  expect(mockProfileValidate).toHaveBeenCalledWith('node-1', 'delete', 'router.yaml', '', expect.any(AbortSignal))
  fireEvent.click(screen.getByRole('checkbox'))
  expect(screen.getByText('bulk_config.submit')).toBeDisabled()
  fireEvent.change(screen.getByLabelText('bulk_config.delete_confirm'), { target: { value: 'router.yaml' } })
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ resource: 'snmp_profile', operation: 'delete', file_name: 'router.yaml' }) })))
})

test('batch profile creation reads selectable built-in YAML into a custom filename and preserves edits between templates', async () => {
  render(<BulkCollectorConfig hosts={hosts} profile onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByText('bulk_config.precheck')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('bulk_config.operation'), { target: { value: 'create' } })
  fireEvent.change(screen.getByLabelText('bulk_config.profile_template'), { target: { value: 'cisco.yaml' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.profile_content')).toHaveValue('device: {vendor: cisco.yaml}\n'))
  expect(mockProfileTemplate).toHaveBeenCalledWith('node-1', 'cisco.yaml', expect.any(AbortSignal))
  expect(screen.getByLabelText('bulk_config.file')).toHaveValue('cisco.yaml')
  const edited = 'device: {vendor: my-edited-router}\n'
  fireEvent.change(screen.getByLabelText('bulk_config.profile_content'), { target: { value: edited } })
  fireEvent.change(screen.getByLabelText('bulk_config.profile_template'), { target: { value: 'huawei.yaml' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.profile_content')).toHaveValue('device: {vendor: huawei.yaml}\n'))
  fireEvent.change(screen.getByLabelText('bulk_config.profile_template'), { target: { value: 'cisco.yaml' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.profile_content')).toHaveValue(edited))
  mockProfileRead.mockRejectedValue(new BulkConfigError('snmp.profile.not_found', 'missing custom file'))
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ resource: 'snmp_profile', operation: 'create', file_name: 'cisco.yaml', content: edited }) })))
})

test('using a built-in template for a batch update preserves the selected custom target and revisions', async () => {
  render(<BulkCollectorConfig hosts={hosts} profile onClose={jest.fn()} />)
  await waitFor(() => expect(screen.getByLabelText('bulk_config.file')).toHaveValue('router.yaml'))
  fireEvent.change(screen.getByLabelText('bulk_config.profile_template'), { target: { value: 'huawei.yaml' } })
  await waitFor(() => expect(screen.getByLabelText('bulk_config.profile_content')).toHaveValue('device: {vendor: huawei.yaml}\n'))
  expect(screen.getByLabelText('bulk_config.file')).toHaveValue('router.yaml')
  fireEvent.click(screen.getByText('bulk_config.precheck'))
  await screen.findByText('bulk_config.ack')
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByText('bulk_config.submit'))
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({ body: expect.objectContaining({ operation: 'update', file_name: 'router.yaml', content: 'device: {vendor: huawei.yaml}\n', targets: expect.arrayContaining([{ host_id: 'node-1', revision: 'a'.repeat(64) }]) }) })))
})


test('a reference host without a catalog cannot submit configuration and can be changed', async () => {
  mockCatalog.mockRejectedValueOnce(new BulkConfigError('catalog.invalid', 'collector catalog is unavailable on this host'))
  render(<BulkCollectorConfig hosts={hosts} onClose={() => {}} />)
  await screen.findByText('bulk_config.errors.catalog.invalid')
  expect(screen.getByText('bulk_config.precheck')).toBeDisabled()
  expect(mockRead).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('bulk_config.source'), { target: { value: hosts[1].conn_id } })
  await waitFor(() => expect(mockCatalog).toHaveBeenLastCalledWith(hosts[1].conn_id, expect.anything()))
  await waitFor(() => expect(screen.queryByText('bulk_config.errors.catalog.invalid')).not.toBeInTheDocument())
})


test('completed task summaries keep a loading state until host details arrive', async () => {
  const info = { task: { id: 'delayed-task', state: 'completed', created_at: 1 }, operation: 'create', resource: 'snmp_profile', input: 'snmp', file_name: 'router.yaml', apply: 'save', counts: [{ state: 'succeeded', count: 3 }] }
  let resolveTargets
  mockRequest.mockImplementation(path => path.startsWith('/tasks?') ? Promise.resolve([info]) : path.includes('/targets?') ? new Promise(resolve => { resolveTargets = resolve }) : Promise.resolve(info))
  render(<BulkCollectorConfig hosts={[]} history onClose={jest.fn()} />)
  await screen.findByText('delayed-task')
  fireEvent.click(screen.getByText('bulk_config.open_task'))
  await waitFor(() => expect(resolveTargets).toBeDefined())
  expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'true')
  expect(screen.getByText('bulk_config.loading_results')).toBeInTheDocument()
  resolveTargets(['one', 'two', 'three'].map(name => ({ host_id: name, host_name: name, state: 'succeeded', config_status: 'succeeded', apply_status: 'not_requested', error_code: '' })))
  await screen.findByText('three')
  expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')
  expect(screen.queryByText('bulk_config.loading_results')).not.toBeInTheDocument()
})

test('completed task details can be refreshed after a request failure', async () => {
  const info = { task: { id: 'retry-details', state: 'completed', created_at: 1 }, operation: 'update', input: 'cpu', file_name: 'cpu.conf', apply: 'save', counts: [{ state: 'succeeded', count: 1 }] }
  let calls = 0
  mockRequest.mockImplementation(path => path.startsWith('/tasks?') ? Promise.resolve([info]) : path.includes('/targets?') ? (++calls === 1 ? Promise.reject(new BulkConfigError('request.failed', 'failed')) : Promise.resolve([{ host_id: 'one', host_name: 'recovered-host', state: 'succeeded', config_status: 'succeeded', apply_status: 'not_requested', error_code: '' }])) : Promise.resolve(info))
  render(<BulkCollectorConfig hosts={[]} history onClose={jest.fn()} />)
  await screen.findByRole('button', { name: 'bulk_config.open_task' })
  fireEvent.click(screen.getByText('bulk_config.open_task'))
  await screen.findByText('bulk_config.results_unavailable')
  fireEvent.click(screen.getByText('bulk_config.refresh_results'))
  await screen.findByText('recovered-host')
  expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')
})


test('precheck capacity blocks submission until oversized targets are explicitly removed', async () => {
  const retain = ReviewContentCache.prototype.retain
  const bounded = new ReviewContentCache(32)
  const spy = jest.spyOn(ReviewContentCache.prototype, 'retain').mockImplementation(content => retain.call(bounded, content))
  mockRead.mockImplementation(host => Promise.resolve({
    content: '[[inputs.cpu]]\npercpu = ' + (host === 'node-1' ? 'true' : 'false') + '\n',
    revision: (host === 'node-1' ? 'a' : 'b').repeat(64),
  }))
  try {
    render(<BulkCollectorConfig hosts={hosts} onClose={jest.fn()} />)
    await review()
    expect(screen.getByText('bulk_config.errors.review.capacity')).toBeInTheDocument()
    expect(screen.getByText('bulk_config.submit')).toBeDisabled()
    expect(mockRequest).not.toHaveBeenCalledWith('/tasks', expect.anything())
    fireEvent.click(screen.getByText('bulk_config.remove_blocked'))
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(screen.getByText('bulk_config.submit'))
    await waitFor(() => expect(mockRequest).toHaveBeenCalledWith('/tasks', expect.objectContaining({
      body: expect.objectContaining({ targets: [{ host_id: 'node-1', revision: 'a'.repeat(64) }] }),
    })))
  } finally { spy.mockRestore() }
})
