import React from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'

const mockList = jest.fn()
const mockDetail = jest.fn()
const mockChange = jest.fn()
const mockReload = jest.fn()
const mockAdmin = jest.fn()
const mockContainer = jest.fn()
const mockConfirm = jest.fn()
const mockDirty = jest.fn()
const mockBack = jest.fn()
const mockEditorCommand = jest.fn()

jest.mock('src/api/api', () => ({
  getSNMPProfiles: (...args: unknown[]) => mockList(...args),
  getSNMPProfile: (...args: unknown[]) => mockDetail(...args),
  changeSNMPProfile: (...args: unknown[]) => mockChange(...args),
  reloadSNMPDatakit: (...args: unknown[]) => mockReload(...args),
}))
jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => mockAdmin() }))
jest.mock('src/helper/helper', () => ({ isContainerMode: () => mockContainer() }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
jest.mock('../DkInfo', () => ({ DkInfoContext: require('react').createContext({ datakit: { id: 'dk-1' }, datakitStat: { snmp_profile_reload_supported: true } }) }))
jest.mock('src/components/DCAEditor/DCAEditor', () => ({
  __esModule: true,
  default: ({ value, setValue, editorOptions, onSave, editorDidMount }: any) => {
    require('react').useEffect(() => { editorDidMount?.({ execCommand: mockEditorCommand }) }, [])
    return <textarea aria-label="yaml-editor" value={value}
      readOnly={editorOptions.readOnly} onKeyDown={event => { if(event.ctrlKey && event.key === 's') onSave?.() }} onChange={(event) => setValue(event.target.value)} />
  },
}))
jest.mock('antd', () => {
  const Input = ({ value, onChange, id, ...props }: any) => <input id={id} value={value} onChange={onChange} aria-label={props['aria-label']} />
  Input.Search = Input
  return {
    Input,
    Button: ({ children, onClick, disabled, ...props }: any) => <button onClick={onClick} disabled={disabled} aria-label={props['aria-label']}>{children}</button>,
    Alert: ({ message, description, action }: any) => <div role="alert"><div>{message}</div><div>{description}</div>{action}</div>,
    Space: ({ children }: any) => <div>{children}</div>,
    Tag: ({ children }: any) => <span>{children}</span>,
    Tooltip: ({ children }: any) => <>{children}</>,
    Spin: () => <div>loading</div>,
    Empty: ({ description }: any) => <div>{description}</div>,
    message: { success: jest.fn(), error: jest.fn() },
    Modal: Object.assign(({ open, onOk, onCancel, children }: any) => open ? <div role="dialog">
      {children}<button onClick={onOk}>create-draft</button><button onClick={onCancel}>cancel-modal</button></div> : null,
    { confirm: (options: any) => mockConfirm(options) }),
  }
})

import SNMPProfiles from './SNMPProfiles'

const custom = { fileName: 'vendor.yaml', category: 'custom', path: '/datakit/conf.d/snmp/extra_profiles/vendor.yaml' }
const builtin = { fileName: 'generic-router.yaml', category: 'builtin', path: '/datakit/conf.d/snmp/profiles/generic-router.yaml' }
const content = "sysobjectid: '1.3.6.1.4.1.12345.*'"

async function mount() {
  render(<SNMPProfiles onBack={mockBack} onDirtyChange={mockDirty} />)
  await screen.findByRole('textbox', { name: 'yaml-editor' })
  await waitFor(() => expect(screen.getByRole('button', { name: 'refresh' })).not.toBeDisabled())
}

beforeEach(() => {
  jest.clearAllMocks()
  mockAdmin.mockReturnValue(true)
  mockContainer.mockReturnValue(false)
  mockList.mockResolvedValue([null, [custom, builtin]])
  mockDetail.mockImplementation(async (_dk, profile) => [null, { content, path: profile.path, revision: 'rev-1' }])
  mockChange.mockResolvedValue([null, { path: custom.path, revision: 'rev-2' }])
  mockReload.mockResolvedValue([null, null])
})

it('edits YAML, preserves revision, and asks for reload only after saving', async () => {
  await mount()
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveAttribute('readonly')
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: content + '\ndevice: {vendor: example}' } })
  expect(mockDirty).toHaveBeenLastCalledWith(true)
  fireEvent.click(screen.getByRole('button', { name: 'save' }))
  await waitFor(() => expect(mockChange).toHaveBeenCalledWith({ id: 'dk-1' }, expect.objectContaining({
    fileName: 'vendor.yaml', category: 'custom', revision: 'rev-1',
  }), 'save'))
  expect(await screen.findByText('snmp_profiles.pending_reload')).toBeInTheDocument()
  expect(mockReload).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.reload' }))
  expect(mockConfirm).toHaveBeenCalled()
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockReload).toHaveBeenCalledWith({ id: 'dk-1' })
})

it('preserves unsaved content when validation fails', async () => {
  mockChange.mockResolvedValue(['missing inherited template', null])
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: 'extends: [missing.yaml]' } })
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.validate' }))
  expect(await screen.findByText(/missing inherited template/)).toBeInTheDocument()
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue('extends: [missing.yaml]')
  expect(screen.queryByText('snmp_profiles.pending_reload')).not.toBeInTheDocument()
  mockChange.mockResolvedValue([null, { path: custom.path, revision: 'rev-1' }])
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.revalidate' }))
  expect(await screen.findByText('snmp_profiles.validated')).toBeInTheDocument()
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue('extends: [missing.yaml]')
  expect(mockReload).not.toHaveBeenCalled()
})

it('collapses a file group without clearing the current editor or unsaved changes', async () => {
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: 'draft content' } })
  const group = screen.getByRole('button', { name: /snmp_profiles.custom 1/ })
  fireEvent.click(group)
  expect(group).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByRole('button', { name: custom.fileName })).not.toBeInTheDocument()
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue('draft content')
  expect(mockDirty).toHaveBeenLastCalledWith(true)
  fireEvent.click(group)
  expect(screen.getByRole('button', { name: custom.fileName })).toBeInTheDocument()
  expect(mockConfirm).not.toHaveBeenCalled()
})

it('keeps built-in profiles read only and copies them into a new custom draft', async () => {
  mockList.mockResolvedValue([null, [builtin]])
  await mount()
  expect(screen.queryByRole('button', { name: 'edit' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.copy' }))
  expect(screen.getByText('snmp_profiles.override_hint')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'create-draft' }))
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).not.toHaveAttribute('readonly')
  fireEvent.click(screen.getByRole('button', { name: 'save' }))
  await waitFor(() => expect(mockChange).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({
    category: 'custom', fileName: builtin.fileName, isNew: true, content,
  }), 'save'))
})

it.each(['viewer', 'container'])('does not expose writes for %s mode', async (mode) => {
  mockAdmin.mockReturnValue(mode !== 'viewer')
  mockContainer.mockReturnValue(mode === 'container')
  await mount()
  expect(screen.getByText('snmp_profiles.readonly')).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'snmp_profiles.new' })).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'edit' })).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'snmp_profiles.reload' })).not.toBeInTheDocument()
})

it('asks before switching away from an unsaved draft', async () => {
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: 'unsaved' } })
  fireEvent.click(screen.getByRole('button', { name: builtin.fileName }))
  expect(mockDetail).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue('unsaved')
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  await waitFor(() => expect(mockDetail).toHaveBeenCalledTimes(2))
})

it('imports a YAML file into a draft without writing it to the host', async () => {
  await mount()
  const file = new File([content], 'imported.yaml', { type: 'application/yaml' })
  Object.defineProperty(file, 'text', { value: async () => content })
  fireEvent.change(screen.getByLabelText('snmp_profiles.import'), { target: { files: [file] } })
  await screen.findByRole('dialog')
  fireEvent.click(screen.getByRole('button', { name: 'create-draft' }))
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue(content)
  expect(mockChange).not.toHaveBeenCalled()
  const draft = screen.getByRole('button', { name: 'imported.yaml' })
  expect(draft).toHaveAttribute('aria-pressed', 'true')
  fireEvent.click(draft)
  expect(mockDetail).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue(content)
})

it('confirms deletion with localized text and sends the current revision', async () => {
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.delete' }))
  expect(mockConfirm.mock.calls[0][0].okText).toBe('snmp_profiles.delete')
  expect(mockChange).not.toHaveBeenCalled()
  mockList.mockResolvedValue([null, [builtin]])
  await act(async () => { await mockConfirm.mock.calls[0][0].onOk() })
  expect(mockChange).toHaveBeenCalledWith({ id: 'dk-1' }, {
    category: 'custom', fileName: custom.fileName, revision: 'rev-1',
  }, 'delete')
  expect(screen.getByText('snmp_profiles.pending_reload')).toBeInTheDocument()
})

it('saves custom YAML with Ctrl+S while keeping built-in files read only', async () => {
  await mount()
  fireEvent.keyDown(screen.getByRole('textbox', { name: 'yaml-editor' }), { key: 's', ctrlKey: true })
  expect(mockChange).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: content + '\ndevice: { vendor: keyboard }' } })
  fireEvent.keyDown(screen.getByRole('textbox', { name: 'yaml-editor' }), { key: 's', ctrlKey: true })
  await waitFor(() => expect(mockChange).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ fileName: 'vendor.yaml', revision: 'rev-1' }), 'save'))
})

it('offers find on read-only profiles and replacement only while editing a custom profile', async () => {
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'editor_workspace.find' }))
  expect(mockEditorCommand).toHaveBeenLastCalledWith('findPersistent')
  expect(screen.queryByRole('button', { name: 'editor_workspace.replace_action' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.click(screen.getByRole('button', { name: 'editor_workspace.replace_action' }))
  expect(mockEditorCommand).toHaveBeenLastCalledWith('replace')
  fireEvent.click(screen.getByRole('button', { name: builtin.fileName }))
  await waitFor(() => expect(screen.getByRole('button', { name: 'snmp_profiles.copy' })).toBeInTheDocument())
  expect(screen.queryByRole('button', { name: 'editor_workspace.replace_action' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'editor_workspace.find' }))
  expect(mockEditorCommand).toHaveBeenLastCalledWith('findPersistent')
  expect(mockChange).not.toHaveBeenCalled()
})

it.each(['invalid.action', 'route.not.found'])('explains unsupported profile management for %s and disables writes', async errorCode => {
  mockList.mockResolvedValue(['legacy action unavailable', null, errorCode])
  render(<SNMPProfiles onBack={mockBack} onDirtyChange={mockDirty} />)
  await screen.findByText('snmp_profiles.unsupported')
  expect(screen.getByText('snmp_profiles.update_required')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'snmp_profiles.new' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'snmp_profiles.import' })).toBeDisabled()
  expect(mockDetail).not.toHaveBeenCalled()
  expect(mockChange).not.toHaveBeenCalled()
  expect(screen.queryByText('snmp_profiles.operation_failed')).not.toBeInTheDocument()
})

it('does not classify an ordinary load failure as unsupported', async () => {
  mockList.mockResolvedValue(['network disconnected', null, 'network.error'])
  render(<SNMPProfiles onBack={mockBack} onDirtyChange={mockDirty} />)
  await screen.findByText('network disconnected')
  expect(screen.queryByText('snmp_profiles.unsupported')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'snmp_profiles.new' })).toBeDisabled()
})

it.each([undefined, false])('keeps file editing available but disables unconfirmed reload support (%s)', async supported => {
  const { DkInfoContext } = require('../DkInfo')
  render(<DkInfoContext.Provider value={{ datakit: { id: 'dk-1' }, datakitStat: { snmp_profile_reload_supported: supported } }}><SNMPProfiles onBack={mockBack} onDirtyChange={mockDirty} /></DkInfoContext.Provider>)
  await screen.findByRole('textbox', { name: 'yaml-editor' })
  expect(screen.getByText('snmp_profiles.reload_unavailable')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'snmp_profiles.reload' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'edit' })).toBeEnabled()
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.reload' }))
  expect(mockReload).not.toHaveBeenCalled()
})

it('preserves a draft when an operation discovers unsupported file management', async () => {
  mockChange.mockResolvedValue(['unsupported', null, 'invalid.action'])
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: 'unsaved-yaml' } })
  fireEvent.click(screen.getByRole('button', { name: 'save' }))
  await screen.findByText('snmp_profiles.unsupported')
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveValue('unsaved-yaml')
  expect(screen.getByRole('textbox', { name: 'yaml-editor' })).toHaveAttribute('readonly')
  expect(mockDirty).toHaveBeenLastCalledWith(true)
})

it('disables an unsupported reload without losing saved-file status', async () => {
  mockReload.mockResolvedValue(['unsupported', null, 'invalid.action'])
  await mount()
  fireEvent.click(screen.getByRole('button', { name: 'edit' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'yaml-editor' }), { target: { value: 'saved-yaml' } })
  fireEvent.click(screen.getByRole('button', { name: 'save' }))
  await screen.findByText('snmp_profiles.pending_reload')
  fireEvent.click(screen.getByRole('button', { name: 'snmp_profiles.reload' }))
  await act(async () => mockConfirm.mock.calls[0][0].onOk())
  expect(screen.getByRole('button', { name: 'snmp_profiles.reload' })).toBeDisabled()
  expect(screen.getByText('snmp_profiles.pending_reload')).toBeInTheDocument()
  expect(screen.getByText('snmp_profiles.reload_unavailable')).toBeInTheDocument()
})
