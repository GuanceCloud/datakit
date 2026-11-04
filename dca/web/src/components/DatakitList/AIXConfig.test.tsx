import React from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import AIXConfig from './AIXConfig'
import { getDatakitConfig, saveDatakitConfig } from 'src/api/api'
import { IDatakit } from 'src/store/type'

let mockCanManage = true
const mockDirty = jest.fn()
let mockEditorSave: (() => void) | undefined
jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => mockCanManage }))
jest.mock('src/pages/Dashboard/Dashboard', () => ({ DashboardContext: require('react').createContext({ setHostDirty: (...args) => mockDirty(...args) }) }))
const mockConfirm = jest.fn()
const mockUseBlocker = jest.fn()
jest.mock('react-router-dom', () => ({ useBlocker: (predicate) => mockUseBlocker(predicate) }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
jest.mock('src/store/baseApi', () => ({ getMsg: (error) => error?.message || '' }))
jest.mock('src/api/api', () => ({ getDatakitConfig: jest.fn(), saveDatakitConfig: jest.fn() }))
jest.mock('../DCAEditor/DCAEditor', () => ({ value, setValue, editorOptions, onSave }) => {
  mockEditorSave = onSave
  return <textarea aria-label="config" readOnly={editorOptions.readOnly} value={value} onChange={e => setValue(e.target.value)} />
})
jest.mock('antd', () => ({
  App: { useApp: () => ({ modal: { confirm: mockConfirm } }) },
  Tabs: ({ items }) => <div>{items.map(item => <span key={item.key}>{item.label}</span>)}</div>,
  Space: ({ children }) => <div>{children}</div>,
  Alert: ({ message }) => <div role="alert">{message}</div>,
  Spin: ({ children }) => <div>{children}</div>,
  Button: ({ children, disabled, loading, onClick }) => <button disabled={disabled || loading} onClick={onClick}>{children}</button>,
}))

const host = { id: 'aix-1', host_name: 'aix', os: 'aix', arch: 'ppc64', ip: '192.0.2.10', status: 'running', alive: true } as IDatakit
const getConfig = getDatakitConfig as jest.Mock
const saveConfig = saveDatakitConfig as jest.Mock
const resolveDatakit = jest.fn()

beforeEach(() => {
  jest.clearAllMocks()
  mockCanManage = true
  resolveDatakit.mockResolvedValue(host)
  mockUseBlocker.mockReturnValue({ state: 'unblocked' })
  mockConfirm.mockReturnValue({ destroy: jest.fn() })
  getConfig.mockResolvedValue([null, 'original'])
  saveConfig.mockResolvedValue([null, { backup: '/custom.toml.bak' }])
})

it('saves through the existing API and restarts only on an explicit click', async () => {
  const onClose = jest.fn(), onRestart = jest.fn()
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={onClose} onRestart={onRestart} />)
  expect(screen.getByText('label.collector_config')).toBeInTheDocument()
  const editor = await screen.findByRole('textbox')
  expect(editor).toHaveAttribute('readonly')
  expect(getConfig).toHaveBeenCalledWith(host, '')
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'updated' } })
  fireEvent.click(screen.getByText('save'))
  await screen.findByText('aix.config_saved')
  expect(saveConfig).toHaveBeenCalledWith(host, { path: '', config: 'updated', isNew: false, inputName: '', isForce: false })
  expect(onRestart).not.toHaveBeenCalled()
  expect(editor).toHaveAttribute('readonly')
  fireEvent.click(screen.getByText('reload'))
  expect(onRestart).toHaveBeenCalledTimes(1)
  expect(onClose).not.toHaveBeenCalled()
})

it('keeps invalid edits available and asks before discarding them', async () => {
  saveConfig.mockResolvedValue(['invalid TOML', null])
  const onClose = jest.fn(), onRestart = jest.fn()
  const view = render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={onClose} onRestart={onRestart} />)
  expect(screen.getByText('label.collector_config')).toBeInTheDocument()
  const editor = await screen.findByRole('textbox')
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'invalid' } })
  fireEvent.click(screen.getByText('save'))
  await screen.findByText('invalid TOML')
  expect(editor).toHaveValue('invalid')
  expect(editor).not.toHaveAttribute('readonly')
  expect(onRestart).not.toHaveBeenCalled()
  const predicate = mockUseBlocker.mock.calls[mockUseBlocker.mock.calls.length - 1][0]
  expect(predicate({ currentLocation: { pathname: '/config' }, nextLocation: { pathname: '/aix' } })).toBe(true)
  const proceed = jest.fn(), reset = jest.fn()
  mockUseBlocker.mockReturnValue({ state: 'blocked', proceed, reset })
  view.rerender(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={onClose} onRestart={onRestart} />)
  const confirmation = mockConfirm.mock.calls[0][0]
  expect(confirmation.title).toBe('aix.discard_changes')
  confirmation.onCancel()
  expect(reset).toHaveBeenCalledTimes(1)
  confirmation.onOk()
  expect(proceed).toHaveBeenCalledTimes(1)
})

it('does not let a late response from another host replace the current editor', async () => {
  let finish: (value: any) => void = () => {}
  getConfig.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  const view = render(<AIXConfig resolveDatakit={resolveDatakit} key="old" datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  view.rerender(<AIXConfig resolveDatakit={resolveDatakit} key="new" datakit={{ ...host, id: 'aix-2' }} onClose={jest.fn()} onRestart={jest.fn()} />)
  await screen.findByRole('textbox')
  await act(async () => { finish([null, 'wrong host']) })
  expect(screen.getByRole('textbox')).toHaveValue('original')
})

it('does not enable editing if the agent lacks the configuration API', async () => {
  getConfig.mockResolvedValue(['unsupported API', null])
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  await screen.findByText('unsupported API')
  await waitFor(() => expect(screen.getByText('edit')).toBeDisabled())
  expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
})


it('keeps configuration read-only without management permission', async () => {
  mockCanManage = false
  const restart = jest.fn()
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={restart} />)
  expect(await screen.findByRole('textbox')).toHaveAttribute('readonly')
  expect(screen.getByText('edit')).toBeDisabled()
  expect(screen.getByText('reload')).toBeDisabled()
  expect(saveConfig).not.toHaveBeenCalled()
  expect(restart).not.toHaveBeenCalled()
})

it('protects workspace switching while editing and clears dirty state after saving', async () => {
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  const editor = await screen.findByRole('textbox')
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'updated' } })
  expect(mockDirty).toHaveBeenLastCalledWith(true)
  fireEvent.click(screen.getByText('save'))
  await screen.findByText('aix.config_saved')
  expect(mockDirty).toHaveBeenLastCalledWith(false)
})


it('handles editor save shortcuts only for permitted, changed configurations', async () => {
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  const editor = await screen.findByRole('textbox')
  expect(mockEditorSave).toEqual(expect.any(Function))
  await act(async () => { mockEditorSave?.() })
  expect(saveConfig).not.toHaveBeenCalled()
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'shortcut edit' } })
  await act(async () => { mockEditorSave?.() })
  expect(saveConfig).toHaveBeenCalledWith(host, expect.objectContaining({ config: 'shortcut edit' }))
  expect(editor).toHaveAttribute('readonly')
  await act(async () => { mockEditorSave?.() })
  expect(saveConfig).toHaveBeenCalledTimes(1)
})

it('shows the actual startup configuration path returned by the host', async () => {
  getConfig.mockResolvedValue([null, { path: '/custom/aix/agent.toml', config: 'original' }])
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  expect(await screen.findByText('/custom/aix/agent.toml')).toBeInTheDocument()
  expect(screen.getByRole('textbox')).toHaveValue('original')
})

it('keeps legacy text responses usable without inventing a configuration path', async () => {
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  expect(await screen.findByText('aix.path_unavailable')).toBeInTheDocument()
  expect(screen.getByRole('textbox')).toHaveValue('original')
  expect(screen.getByText('edit')).not.toBeDisabled()
})

it('saves edited content using the refreshed host ID without reloading the editor', async () => {
  resolveDatakit.mockResolvedValue({ ...host, id: 'aix-new' })
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  const editor = await screen.findByRole('textbox')
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'unsaved edit' } })
  fireEvent.click(screen.getByText('save'))
  await screen.findByText('aix.config_saved')
  expect(saveConfig).toHaveBeenCalledWith(expect.objectContaining({ id: 'aix-new' }), expect.objectContaining({ config: 'unsaved edit' }))
  expect(getConfig).toHaveBeenCalledTimes(1)
  expect(editor).toHaveValue('unsaved edit')
})

it('keeps edits and does not save when the current connection cannot be resolved', async () => {
  resolveDatakit.mockRejectedValue(new Error('offline'))
  render(<AIXConfig resolveDatakit={resolveDatakit} datakit={host} onClose={jest.fn()} onRestart={jest.fn()} />)
  const editor = await screen.findByRole('textbox')
  fireEvent.click(screen.getByText('edit'))
  fireEvent.change(editor, { target: { value: 'unsaved edit' } })
  fireEvent.click(screen.getByText('save'))
  await screen.findByText('api.data.fetch.failed')
  expect(saveConfig).not.toHaveBeenCalled()
  expect(editor).toHaveValue('unsaved edit')
  expect(editor).not.toHaveAttribute('readonly')
})
