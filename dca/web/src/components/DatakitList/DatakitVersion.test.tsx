import { fireEvent, render, screen } from '@testing-library/react'
import { DatakitVersion } from './DatakitVersion'
import { DCA_STATUS, IDatakit } from 'src/store/type'

const mockT = (key: string) => key
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: mockT }) }))
jest.mock('src/store/baseApi', () => ({ getMsg: jest.fn() }))
jest.mock('antd', () => ({
  Button: ({ onClick, disabled, ...props }: any) => <button onClick={onClick} disabled={disabled} aria-label={props['aria-label']} />,
  Space: ({ children }: any) => <span>{children}</span>,
  Tooltip: ({ title, children }: any) => <span>{children}<span role="tooltip">{title}</span></span>,
}))

const host = { id: '1', host_name: 'test-host', version: '1.90.0', status: DCA_STATUS.RUNNING, alive: true } as IDatakit
const versions = { v1: '1.94.1', v2: '2.9.0' }

describe('host version column', () => {
  it.each([['1.90.0', '1.94.1'], ['2.8.0', '2.9.0']])('offers the matching release line for %s', (version, target) => {
    const onUpgrade = jest.fn()
    render(<DatakitVersion host={{ ...host, version }} versions={versions} canManage onUpgrade={onUpgrade} />)
    expect(screen.getByText(version)).toBeInTheDocument()
    expect(screen.getByRole('tooltip')).toHaveTextContent(`${version} → ${target}`)
    fireEvent.click(screen.getByRole('button', { name: `upgrade test-host → ${target}` }))
    expect(onUpgrade).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['read-only account', {}, false, 'api.permission.denied'],
    ['offline host', { status: DCA_STATUS.OFFLINE }, true, 'datakit.operation_disabled.not_running'],
    ['lost session', { alive: false }, true, 'datakit.operation_disabled.no_session'],
    ['container', { run_in_container: true }, true, 'datakit.operation_disabled.container_upgrade'],
    ['already upgrading', { status: DCA_STATUS.UPGRADING }, true, 'datakit.operation_disabled.not_running'],
  ])('explains and blocks upgrading for %s', (_, change, canManage, reason) => {
    const onUpgrade = jest.fn()
    render(<DatakitVersion host={{ ...host, ...change }} versions={versions} canManage={canManage} onUpgrade={onUpgrade} />)
    const button = screen.getByRole('button')
    expect(button).toBeDisabled()
    expect(screen.getByRole('tooltip')).toHaveTextContent(reason)
    expect(screen.getByRole('tooltip')).toHaveTextContent('1.90.0 → 1.94.1')
    fireEvent.click(button)
    expect(onUpgrade).not.toHaveBeenCalled()
  })

  it.each(['1.94.1', '1.99.0', 'unknown', ''])('does not offer an invalid upgrade for version %s', version => {
    render(<DatakitVersion host={{ ...host, version }} versions={versions} canManage onUpgrade={jest.fn()} />)
    expect(screen.getByText(version || '—')).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('shows the installed version while release metadata is unavailable', () => {
    render(<DatakitVersion host={host} versions={{}} canManage onUpgrade={jest.fn()} />)
    expect(screen.getByText('1.90.0')).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })
})
