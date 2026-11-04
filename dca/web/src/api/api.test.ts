jest.mock('src/store/baseApi', () => ({
  getMsg: jest.fn((err) => err.message || err.errorCode),
}));

import { changeSNMPProfile, downloadLogFile, getDatakitConfig, getLogTail, getSNMPProfile, getSNMPProfiles, reloadSNMPDatakit, saveDatakitConfig } from './api';
import { type IDatakit } from '../store/type';

describe('datakit api query params', () => {
  const datakit = { id: 'dk-1' } as IDatakit;

  beforeEach(() => {
    require('src/store/baseApi').getMsg.mockImplementation((err: any) => err.message || err.errorCode);
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it.each(['list', 'detail', 'save', 'reload'])('preserves the unsupported error code for SNMP %s', async operation => {
    jest.spyOn(global, 'fetch').mockResolvedValue({ status: 200,
      json: async () => ({ code: 500, success: false, errorCode: 'invalid.action', message: 'legacy action unavailable' }),
    } as Response);
    const profile = { fileName: 'custom.yaml', category: 'custom' as const, path: '/profiles/custom.yaml', revision: 'r1' };
    const result = operation === 'list' ? await getSNMPProfiles(datakit) : operation === 'detail' ? await getSNMPProfile(datakit, profile)
      : operation === 'save' ? await changeSNMPProfile(datakit, profile, 'save') : await reloadSNMPDatakit(datakit);
    expect(result).toEqual(['legacy action unavailable', null, 'invalid.action']);
  });

  it('encodes query parameter values', async () => {
    const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({
      status: 200,
      json: async () => ({
        code: 200,
        content: 'ok',
        success: true,
      }),
    } as Response);

    await getDatakitConfig(datakit, '/usr/local/datakit/conf.d/a&b #1.conf');

    const url = fetchMock.mock.calls[0][0] as string;
    expect(url).toContain('datakit_id=dk-1');
    expect(url).toContain('path=%2Fusr%2Flocal%2Fdatakit%2Fconf.d%2Fa%26b%20%231.conf');
    expect(url).not.toContain('/usr/local/datakit/conf.d/a&b #1.conf');
  });

  it('recognizes browser session expiry while preserving the DataKit token distinction', async () => {
    const { getMsg } = require('src/store/baseApi');
    getMsg.mockImplementation((err: any) => err.message || err.errorCode);
    const listener = jest.fn();
    window.addEventListener('dca-session-expired', listener);
    const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({ status: 200,
      json: async () => ({ code: 401, success: false, errorCode: 'session.expired' }),
    } as Response);
    const [expired] = await getDatakitConfig(datakit, '/config.conf');
    expect(expired).toBe('session.expired');
    expect(listener).toHaveBeenCalledTimes(1);
    fetchMock.mockResolvedValue({ status: 200,
      json: async () => ({ code: 401, success: false, errorCode: 'datakit.token.invalid' }),
    } as Response);
    await getDatakitConfig(datakit, '/config.conf');
    expect(listener).toHaveBeenCalledTimes(1);
    window.removeEventListener('dca-session-expired', listener);
  });

  it('uses separate AIX configuration endpoints', async () => {
    const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({
      status: 200,
      json: async () => ({ code: 200, success: true, content: {} }),
    } as Response);
    const aix = { ...datakit, os: 'aix' };
    await getDatakitConfig(aix, '');
    expect(fetchMock.mock.calls[0][0]).toBe('/api/datakitaix/getConfig?path=&with_path=true&datakit_id=dk-1');
    await saveDatakitConfig(aix, { path: '', config: 'test', isNew: false, inputName: '', isForce: false });
    expect(fetchMock.mock.calls[1][0]).toBe('/api/datakitaix/saveConfig?datakit_id=dk-1');
  });

  it('does not log request bodies on successful requests', async () => {
    jest.spyOn(global, 'fetch').mockResolvedValue({
      status: 200,
      json: async () => ({
        code: 200,
        content: {},
        success: true,
      }),
    } as Response);
    const debugSpy = jest.spyOn(console, 'debug').mockImplementation(() => undefined);

    await saveDatakitConfig(datakit, {
      path: '/usr/local/datakit/conf.d/secret.conf',
      config: 'token = "secret-token"',
      isNew: false,
      inputName: 'cpu',
      isForce: false,
    });

    expect(debugSpy).not.toHaveBeenCalled();
  });

  it('encodes datakit id on non-GET requests', async () => {
    const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({
      status: 200,
      json: async () => ({
        code: 200,
        content: {},
        success: true,
      }),
    } as Response);

    await saveDatakitConfig({ ...datakit, id: 'dk&bad=1' }, {
      path: '/usr/local/datakit/conf.d/cpu.conf',
      config: 'interval = "10s"',
      isNew: false,
      inputName: 'cpu',
      isForce: false,
    });

    const url = fetchMock.mock.calls[0][0] as string;
    expect(url).toContain('datakit_id=dk%26bad%3D1');
    expect(url).not.toContain('datakit_id=dk&bad=1');
  });

  it('encodes log tail query values', async () => {
    const fetchMock = jest.spyOn(global, 'fetch').mockResolvedValue({
      status: 200,
      body: {
        getReader: jest.fn(),
      },
    } as unknown as Response);

    await getLogTail({ ...datakit, id: 'dk&bad=1' }, 'gin.log&debug=true');

    const url = fetchMock.mock.calls[0][0] as string;
    expect(url).toBe('/api/datakit/log/tail?datakit_id=dk%26bad%3D1&type=gin.log%26debug%3Dtrue');
    expect(url).not.toContain('dk&bad=1');
    expect(url).not.toContain('gin.log&debug=true');
  });

  it('encodes log download query values', async () => {
    const openSpy = jest.spyOn(window, 'open').mockImplementation(() => null);

    await downloadLogFile({ ...datakit, id: 'dk&bad=1' }, 'gin.log&debug=true');

    expect(openSpy).toHaveBeenCalledWith('/api/datakit/log/download?datakit_id=dk%26bad%3D1&type=gin.log%26debug%3Dtrue');
  });

  it('returns an error when log download window is blocked', async () => {
    jest.spyOn(window, 'open').mockImplementation(() => null);

    const err = await downloadLogFile(datakit);

    expect(err).toBe('download log failed');
  });
});
