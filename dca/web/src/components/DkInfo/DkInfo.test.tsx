import React from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';

const mockLocation = {
  pathname: '/dashboard/log',
  state: {
    datakit: {
      id: 'dk-1',
      host_name: 'dk-host',
      os: 'linux',
      status: 'running',
      version: '1.0.0',
      run_in_container: false,
    },
  },
};

const mockGetDatakitStat = jest.fn();
const mockSearchHosts = jest.fn(() => ({ unwrap: () => Promise.resolve({ success: true, content: { data: [] } }), abort: jest.fn() }));
const mockNavigate = jest.fn();
const mockUseLazyGetDatakitStatQuery = jest.fn();
const mockUseLazyReloadDatakitQuery = jest.fn();
const mockUseLazyUpgradeDatakitQuery = jest.fn();
const mockModalConfirm = jest.fn();
const mockOperation = jest.fn();
const mockHostSelector: { onChange?: (...args: any[]) => void } = {};

jest.mock('react-redux', () => ({
  connect: () => (component: unknown) => component,
}));

jest.mock('react-router-dom', () => ({
  useLocation: () => mockLocation,
  useNavigate: () => mockNavigate,
  Outlet: () => {
    const React = require('react');
    const { DkInfoContext } = require('./DkInfo');
    const context = React.useContext(DkInfoContext);
    return <div>outlet rendered<input aria-label="test-draft" defaultValue="original" /><button onClick={() => context.setHasUnsavedChanges(true)}>mark-dirty</button><button onClick={() => context.setHasUnsavedChanges(false)}>mark-clean</button></div>;
  },
}));

jest.mock('src/hooks/useIsAdmin', () => ({ useCanManageDatakit: () => true }));

jest.mock('src/hooks', () => ({
  useAppSelector: jest.fn(() => []),
}));

jest.mock('src/store/datakitApi', () => ({
  useLazyGetDatakitListQuery: () => [mockSearchHosts],
  useLazyGetDatakitStatQuery: (...args: unknown[]) => mockUseLazyGetDatakitStatQuery(...args),
  useLazyReloadDatakitQuery: (...args: unknown[]) => mockUseLazyReloadDatakitQuery(...args),
  useLazyUpgradeDatakitQuery: (...args: unknown[]) => mockUseLazyUpgradeDatakitQuery(...args),
}));

jest.mock('src/helper/helper', () => ({
  alertError: jest.fn(),
  getLatestDatakitVersion: (version, latestVersions) => latestVersions[`v${version.split('.')[0]}`],
  isContainerMode: (dk) => !!dk?.run_in_container,
  isDatakitManagement: (dk) => dk?.status === 'running',
  isDatakitSessionLost: (dk) => dk?.status === 'running' && dk?.alive === false,
  isNewerDatakitVersionAvailable: (version, latestVersions) => version !== latestVersions[`v${version.split('.')[0]}`],
}));

jest.mock('../DatakitInfoNav/DatakitInfoNav', () => ({
  DatakitInfoNav: () => <div>datakit nav</div>,
}));

jest.mock('../DatakitList/BulkHostOperation', () => ({
  BulkHostOperation: (props: any) => {
    mockOperation(props);
    return <div role="dialog"><span>{props.operation}</span><button onClick={() => props.onVerified({ ...props.hosts[0], id: 'reconnected-id', version: '1.94.2', start_time: 20 })}>verify-operation</button><button onClick={props.onClose}>close-operation</button></div>;
  },
}));

jest.mock('src/pages/Dashboard/Dashboard', () => {
  const React = require('react');
  return {
    DashboardContext: React.createContext({ latestDatakitVersions: { v1: '1.0.0', v2: '2.0.0' } }),
    getOSIcon: jest.fn(() => ''),
  };
});

jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => {
      if (key === 'datakit.operation_disabled.container_reload') return 'container reload disabled';
      if (key === 'datakit.operation_disabled.container_upgrade') return 'container upgrade disabled';
      if (key === 'datakit.operation_disabled.latest_version') return 'latest version disabled';
      if (key === 'datakit.operation_disabled.not_running') return 'not running disabled';
      return key;
    },
  }),
}));

jest.mock('antd', () => {
  const actual = jest.requireActual('antd');
  return {
    ...actual,
    App: {
      useApp: () => ({
        modal: {
          confirm: (...args: unknown[]) => mockModalConfirm(...args),
        },
      }),
    },
    Tooltip: ({ children, title }: any) => <div title={title}>{children}</div>,
    Select: (props: any) => {
      mockHostSelector.onChange = props.onChange;
      return <actual.Select {...props} />;
    },
  };
});

const DkInfo = require('./DkInfo').default;

describe('DkInfo', () => {
  beforeEach(() => {
    mockSearchHosts.mockImplementation(() => ({ unwrap: () => Promise.resolve({ success: true, content: { data: [] } }), abort: jest.fn() }));
    mockGetDatakitStat.mockClear();
    mockModalConfirm.mockClear();
    mockOperation.mockClear();
    mockNavigate.mockClear();
    mockLocation.pathname = '/dashboard/log';
    mockLocation.state.datakit = {
      id: 'dk-1',
      host_name: 'dk-host',
      os: 'linux',
      status: 'running',
      version: '1.0.0',
      run_in_container: false,
    };
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { currentData: undefined, isFetching: false, isError: true }]);
    mockUseLazyReloadDatakitQuery.mockReturnValue([jest.fn(), { isFetching: false, isError: false }]);
    mockUseLazyUpgradeDatakitQuery.mockReturnValue([jest.fn(), { isFetching: false, isError: false }]);
  });

  it('renders child pages that do not require stats even when stats loading failed', () => {
    render(<DkInfo />);

    expect(screen.getByText('outlet rendered')).toBeInTheDocument();
    expect(screen.queryByText('network_error')).not.toBeInTheDocument();
    expect(mockGetDatakitStat).toHaveBeenCalled();
  });

  it('keeps runinfo blocked when stats are unavailable', async () => {
    mockLocation.pathname = '/dashboard/runinfo';

    render(<DkInfo />);

    await waitFor(() => {
      expect(screen.getByText('network_error')).toBeInTheDocument();
    });
    expect(screen.queryByText('outlet rendered')).not.toBeInTheDocument();
  });

  it.each(['/dashboard/config', '/dashboard/pipeline'])('preserves the editor during refresh, failure and recovery on %s', async (pathname) => {
    mockLocation.pathname = pathname;
    const response = { content: { hostname: 'initial-host' } };
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { currentData: response, isFetching: false, isError: false }]);
    const view = render(<DkInfo />);
    const draft = await screen.findByRole('textbox', { name: 'test-draft' });
    fireEvent.change(draft, { target: { value: 'unsaved content' } });
    fireEvent.click(screen.getByText('mark-dirty'));
    fireEvent.click(screen.getByRole('button', { name: /refresh/ }));
    expect(mockGetDatakitStat).toHaveBeenCalledTimes(2);
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { currentData: response, isFetching: true, isError: false }]);
    view.rerender(<DkInfo />);
    expect(screen.getByRole('textbox', { name: 'test-draft' })).toBe(draft);
    expect(draft).toHaveValue('unsaved content');
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { currentData: undefined, isFetching: false, isError: true }]);
    view.rerender(<DkInfo />);
    expect(screen.getByRole('alert')).toHaveTextContent('network_error');
    expect(draft).toHaveValue('unsaved content');
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { currentData: { content: { hostname: 'updated-host' } }, isFetching: false, isError: false }]);
    view.rerender(<DkInfo />);
    expect(screen.getByRole('textbox', { name: 'test-draft' })).toBe(draft);
    expect(draft).toHaveValue('unsaved content');
  });

  it('guards browser refresh only while there is a draft and removes the guard on unmount', async () => {
    const view = render(<DkInfo />);
    const initial = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(initial);
    expect(initial.defaultPrevented).toBe(false);
    fireEvent.click(screen.getByText('mark-dirty'));
    const dirty = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(dirty);
    expect(dirty.defaultPrevented).toBe(true);
    fireEvent.click(screen.getByText('mark-clean'));
    const clean = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(clean);
    expect(clean.defaultPrevented).toBe(false);
    fireEvent.click(screen.getByText('mark-dirty'));
    view.unmount();
    const unmounted = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(unmounted);
    expect(unmounted.defaultPrevented).toBe(false);
  });

  it('does not retain another host snapshot when switching after a refresh failure', async () => {
    mockLocation.pathname = '/dashboard/config';
    const previous = { content: { hostname: 'previous-host' } };
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { data: previous, currentData: previous, isFetching: false, isError: false }]);
    const view = render(<DkInfo />);
    await screen.findByText('outlet rendered');
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { data: previous, currentData: previous, isFetching: false, isError: true }]);
    view.rerender(<DkInfo />);
    mockUseLazyGetDatakitStatQuery.mockReturnValue([mockGetDatakitStat, { data: previous, currentData: undefined, isFetching: true, isError: false }]);
    act(() => mockHostSelector.onChange?.('dk-2', { datakit: { ...mockLocation.state.datakit, id: 'dk-2', host_name: 'new-host' } }));
    expect(screen.queryByText('outlet rendered')).not.toBeInTheDocument();
    expect(mockGetDatakitStat).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'dk-2' }));
  });

  it('keeps config blocked when stats are unavailable', async () => {
    mockLocation.pathname = '/dashboard/config';

    render(<DkInfo />);

    await waitFor(() => {
      expect(screen.getByText('network_error')).toBeInTheDocument();
    });
    expect(screen.queryByText('outlet rendered')).not.toBeInTheDocument();
  });

  it('explains disabled upgrade and reload actions in the management header', () => {
    mockLocation.pathname = '/dashboard/log';
    mockLocation.state.datakit = {
      id: 'dk-1',
      host_name: 'dk-host',
      os: 'linux',
      status: 'offline',
      version: '1.0.0',
      run_in_container: false,
    };

    render(<DkInfo />);

    expect(screen.getAllByTitle('not running disabled')).toHaveLength(2);
    expect(screen.getByRole('button', { name: /upgrade/i })).toBeDisabled();
    expect(screen.getByRole('button', { name: /reload/i })).toBeDisabled();
  });

  it.each([['1.93.0', '1.94.2'], ['2.14.0', '2.15.0']])('uses the shared verified operation flow for upgrades from %s', async (version, targetVersion) => {
    mockLocation.state.datakit.version = version;
    const upgrade = jest.fn(() => ({ unwrap: () => Promise.resolve({ success: true }) }));
    mockUseLazyUpgradeDatakitQuery.mockReturnValue([upgrade, { isFetching: false, isError: false }]);
    const { DashboardContext } = require('src/pages/Dashboard/Dashboard');
    render(<DashboardContext.Provider value={{ latestDatakitVersions: { v1: '1.94.2', v2: '2.15.0' } }}><DkInfo /></DashboardContext.Provider>);
    fireEvent.click(screen.getByRole('button', { name: /upgrade/i }));
    expect(upgrade).not.toHaveBeenCalled();
    expect(mockOperation).toHaveBeenCalledWith(expect.objectContaining({ operation: 'upgrade', hosts: [expect.objectContaining({ id: 'dk-1', version })], versions: expect.objectContaining({ [`v${version.split('.')[0]}`]: targetVersion }) }));
    expect(upgrade).not.toHaveBeenCalled();
  });

  it('updates the detail host only after restart verification reports a reconnected host', () => {
    render(<DkInfo />);
    fireEvent.click(screen.getByRole('button', { name: /reload/i }));
    expect(mockOperation).toHaveBeenCalledWith(expect.objectContaining({ operation: 'restart', hosts: [mockLocation.state.datakit] }));
    expect(mockGetDatakitStat).toHaveBeenLastCalledWith(mockLocation.state.datakit);
    fireEvent.click(screen.getByText('verify-operation'));
    expect(mockGetDatakitStat).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'reconnected-id', start_time: 20 }));
    expect(mockNavigate).toHaveBeenCalledWith('/dashboard/log', expect.objectContaining({ replace: true, state: { datakit: expect.objectContaining({ id: 'reconnected-id' }) } }));
  });

  it('keeps unsaved content protected when opening or canceling a host operation', () => {
    render(<DkInfo />);
    const draft = screen.getByLabelText('test-draft');
    fireEvent.change(draft, { target: { value: 'unsaved-config' } });
    fireEvent.click(screen.getByText('mark-dirty'));
    fireEvent.click(screen.getByRole('button', { name: /reload/i }));
    expect(mockOperation).not.toHaveBeenCalled();
    expect(mockModalConfirm).toHaveBeenCalledWith(expect.objectContaining({ content: 'host_explorer.operation_dirty_hint' }));
    act(() => mockModalConfirm.mock.calls[0][0].onOk());
    fireEvent.click(screen.getByText('close-operation'));
    expect(draft).toHaveValue('unsaved-config');
    const unload = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(unload);
    expect(unload.defaultPrevented).toBe(true);
  });

  it('keeps the current host until unsaved edits are explicitly discarded', () => {
    render(<DkInfo />);
    fireEvent.click(screen.getByRole('button', { name: 'mark-dirty' }));
    const next = { ...mockLocation.state.datakit, id: 'dk-2', host_name: 'next-host' };
    act(() => { mockHostSelector.onChange?.('next-host', { datakit: next }); });
    expect(mockModalConfirm).toHaveBeenCalledWith(expect.objectContaining({ content: 'edit_state_away' }));
    expect(mockGetDatakitStat).toHaveBeenLastCalledWith(mockLocation.state.datakit);
    act(() => { mockModalConfirm.mock.calls[0][0].onOk(); });
    expect(mockGetDatakitStat).toHaveBeenLastCalledWith(next);
  });
});
