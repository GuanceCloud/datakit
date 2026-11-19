import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';

const mockAlertError = jest.fn();
const mockMessageSuccess = jest.fn();
const mockModalConfirm = jest.fn(({ onOk }) => onOk?.());
const mockModalInfo = jest.fn();
const mockIsAdmin = jest.fn(() => true);
const mockGetDatakitConfig = jest.fn();
const mockSaveDatakitConfig = jest.fn();
const mockDeleteDatakitConfig = jest.fn();
const mockWindowOpen = jest.fn();

jest.mock('react-router-dom', () => ({
  useBlocker: () => ({ state: 'unblocked', proceed: jest.fn(), reset: jest.fn() }),
}));

jest.mock('src/hooks/useIsAdmin', () => ({
  __esModule: true,
  useCanManageDatakit: () => mockIsAdmin(),
}));

jest.mock('src/helper/helper', () => ({
  __esModule: true,
  alertError: (...args: unknown[]) => mockAlertError(...args),
  isContainerMode: jest.fn(() => false),
}));

jest.mock('../../../api/api', () => ({
  getDatakitConfig: (...args: unknown[]) => mockGetDatakitConfig(...args),
  saveDatakitConfig: (...args: unknown[]) => mockSaveDatakitConfig(...args),
  deleteDatakitConfig: (...args: unknown[]) => mockDeleteDatakitConfig(...args),
}));

jest.mock('src/components/Common/ResizeBar/ResizeBar', () => () => <div>resize-bar</div>);

jest.mock('src/components/DCAEditor/DCAEditor', () => ({
  __esModule: true,
  default: ({ value, setValue, editorOptions }: any) => <>
    <pre>{value}</pre>
    {!editorOptions?.readOnly && <textarea aria-label="edit config" value={value} onChange={e => setValue(e.target.value)} />}
  </>,
}));

jest.mock('./SNMPProfiles', () => ({ __esModule: true, default: ({ onBack }: any) => <div><h2>profile-manager</h2><button onClick={onBack}>back-config</button></div> }));

jest.mock('src/config', () => ({
  __esModule: true,
  default: {
    docURL: 'https://docs.example.com',
  },
}));

jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

jest.mock('../DkInfo', () => {
  const React = require('react');
  return {
    DkInfoContext: React.createContext({
      datakit: undefined,
      datakitStat: undefined,
    }),
  };
});

jest.mock('antd', () => {
  const React = require('react');
  return {
    Button: ({ children, onClick, disabled }: any) => <button disabled={disabled} onClick={onClick}>{children}</button>,
    Input: ({ value, onChange }: any) => <input value={value} onChange={onChange} />,
    message: {
      success: (content: any) => mockMessageSuccess(content),
    },
    Modal: Object.assign(({ open, onOk, onCancel, children }: any) => open ? (
      <div>
        {children}
        <button onClick={onOk}>modal_ok</button>
        <button onClick={onCancel}>modal_cancel</button>
      </div>
    ) : null, {
      confirm: (config: any) => mockModalConfirm(config),
      info: (config: any) => mockModalInfo(config),
    }),
    Dropdown: ({ children, menu }: any) => <div>{children}{menu?.items?.map((item: any) => <button key={item.key} disabled={item.disabled} onClick={() => menu.onClick?.({key: item.key})}>{item.label}</button>)}</div>,
    Space: ({ children }: any) => <div>{children}</div>,
    Tooltip: ({ children }: any) => <div>{children}</div>,
    Typography: {
      Text: ({ children, onClick }: any) => <span onClick={onClick}>{children}</span>,
    },
  };
});

jest.mock('@ant-design/icons', () => ({
  FileTextOutlined: (props: any) => <span {...props}>file</span>,
  CaretRightOutlined: () => <span>right</span>,
  CaretDownOutlined: () => <span>down</span>,
  ExclamationCircleOutlined: () => <span>confirm</span>,
  EditOutlined: () => <span>edit</span>,
  QuestionCircleFilled: () => <span>question</span>,
}));

const Config = require('./Config').default;
const { DkInfoContext } = require('../DkInfo');

function renderConfig(overrides?: any) {
  const contextValue = {
    datakit: {
      id: 'dk-1',
      os: 'linux',
    },
    datakitStat: {
      os_arch: 'linux/amd64',
      config_info: {
        datakit: {
          sample_config: 'hostname = "demo"',
          config_paths: [{ path: '/usr/local/datakit/datakit.conf', loaded: 1 }],
        },
        inputs: {
          cpu: {
            sample_config: 'interval = "10s"',
            config_dir: '/usr/local/datakit/conf.d',
            catalog: '',
            config_paths: [{ path: '/usr/local/datakit/conf.d/cpu.conf', loaded: 1 }],
          },
          disk: {
            sample_config: 'mount_points = ["/"]',
            config_dir: '/usr/local/datakit/conf.d',
            catalog: 'host',
            config_paths: [],
          },
          self: {
            sample_config: '',
            config_dir: '',
            catalog: '',
            config_paths: [],
          },
        },
      },
      ...(overrides?.datakitStat || {}),
    },
    ...(overrides || {}),
  };

  return render(
    <DkInfoContext.Provider value={contextValue}>
      <Config />
    </DkInfoContext.Provider>
  );
}

describe('Config', () => {
  beforeEach(() => {
    jest.clearAllMocks();
    mockGetDatakitConfig.mockResolvedValue([null, 'interval = "10s"\n']);
    mockSaveDatakitConfig.mockResolvedValue([null, null]);
    mockDeleteDatakitConfig.mockResolvedValue([null]);
    mockWindowOpen.mockReset();
    window.open = mockWindowOpen as any;
  });

  it('renders configured files and sample list from datakit stats', async () => {
    renderConfig();

    expect(await screen.findByText('datakit.conf')).toBeInTheDocument();
    expect(screen.getAllByText('cpu').length).toBeGreaterThan(0);
    expect(screen.getByText('cpu.conf')).toBeInTheDocument();
    expect(screen.getByText('disk')).toBeInTheDocument();
    expect(screen.queryByText('self')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'SNMP Profiles' })).toBeInTheDocument();
  });

  it('loads config content when selecting an existing config file', async () => {
    renderConfig();

    fireEvent.click(await screen.findAllByText('cpu').then((els) => els[0]));
    fireEvent.click(await screen.findByText('cpu.conf'));

    await waitFor(() => {
      expect(mockGetDatakitConfig).toHaveBeenCalledWith(
        expect.objectContaining({ id: 'dk-1' }),
        '/usr/local/datakit/conf.d/cpu.conf', undefined
      );
    });
    expect(await screen.findByText(/interval = "10s"/)).toBeInTheDocument();
    expect(screen.getByText('/usr/local/datakit/conf.d/cpu.conf')).toBeInTheDocument();
  });

  it('sends the original revision and reloads the masked main config after rotating a token', async () => {
    mockIsAdmin.mockReturnValue(true);
    const masked = '[dataway]\nurls = ["https://example.invalid?token=******"]';
    mockGetDatakitConfig.mockResolvedValue([null, { content: masked, revision: 'original-revision' }]);
    renderConfig();
    fireEvent.click(await screen.findByText('datakit.conf'));
    await screen.findByText(masked, { normalizer: text => text });
    fireEvent.click(screen.getByRole('button', { name: 'edit edit' }));
    const rotated = masked.replace('******', 'test-replacement');
    fireEvent.change(screen.getByLabelText('edit config'), { target: { value: rotated } });
    fireEvent.click(screen.getByRole('button', { name: 'save' }));
    await waitFor(() => expect(mockSaveDatakitConfig).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'dk-1' }), expect.objectContaining({ revision: 'original-revision', config: rotated })));
    await waitFor(() => expect(mockGetDatakitConfig).toHaveBeenCalledTimes(2));
    expect(await screen.findByText(masked, { normalizer: text => text })).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent('test-replacement');
  });

  it('switches to new config mode when selecting a sample config', async () => {
    renderConfig();

    fireEvent.click(screen.getByRole('tab', {name: /editor_workspace.official_sample/}));
    fireEvent.click(await screen.findByText('disk'));

    expect(screen.getByText('config.new_config_message')).toBeInTheDocument();
    expect(screen.getByText('mount_points = ["/"]')).toBeInTheDocument();
    expect(screen.getByText('editor_workspace.compare_sample')).toBeInTheDocument();
  });
  it('opens the real profile manager from the persistent directory footer and returns', async () => {
    renderConfig();
    fireEvent.click(screen.getByRole('button', { name: 'SNMP Profiles' }));
    expect(await screen.findByText('profile-manager')).toBeInTheDocument();
    fireEvent.click(screen.getByText('back-config'));
    expect(screen.getByRole('button', { name: 'SNMP Profiles' })).toBeInTheDocument();
  });

  it('marks a missing file, recovers after restore, and blocks saving a file removed during editing', async () => {
    mockIsAdmin.mockReturnValue(true);
    const host = { id: 'dk-1', os: 'linux' };
    const context = (missing: boolean) => ({ datakit: host, datakitStat: {
      os_arch: 'linux/amd64', config_info: { inputs: { cpu: {
        sample_config: 'interval = "10s"', config_dir: '/usr/local/datakit/conf.d',
        config_paths: [{ path: '/usr/local/datakit/conf.d/cpu.conf', loaded: 2, missing }],
      } } },
    } });
    const view = render(<DkInfoContext.Provider value={context(true)}><Config /></DkInfoContext.Provider>);
    const file = () => screen.getByText('cpu.conf').closest('button')!;
    expect(file()).toBeDisabled();
    expect(screen.getByText('config.disk_file_missing')).toBeInTheDocument();
    fireEvent.click(file());
    expect(mockGetDatakitConfig).not.toHaveBeenCalled();
    view.rerender(<DkInfoContext.Provider value={context(false)}><Config /></DkInfoContext.Provider>);
    expect(file()).toBeEnabled();
    fireEvent.click(file());
    await screen.findByText('interval = "10s"');
    fireEvent.click(screen.getByRole('button', { name: 'edit edit' }));
    view.rerender(<DkInfoContext.Provider value={context(true)}><Config /></DkInfoContext.Provider>);
    expect(screen.getByText('config.disk_file_missing_detail')).toBeInTheDocument();
    expect(screen.getByText('interval = "10s"')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'save' })).toBeDisabled();
    expect(mockSaveDatakitConfig).not.toHaveBeenCalled();
  });

});
