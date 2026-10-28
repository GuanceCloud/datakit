jest.mock('src/helper/helper', () => ({
  alertError: jest.fn(),
}));

jest.mock('.', () => ({
  clearStore: jest.fn(() => Promise.resolve()),
}));

jest.mock('@reduxjs/toolkit/query/react', () => ({
  fetchBaseQuery: jest.fn(),
  createApi: jest.fn(() => ({})),
}));

jest.mock('../i18n', () => ({
  __esModule: true,
  default: {
    t: (key: string) => key,
  },
}));

const fs = require('fs');
const path = require('path');
export {};

describe('getMsg', () => {
  beforeEach(() => {
    jest.resetModules();
    jest.clearAllMocks();
  });

  it('formats object error messages without rendering [object Object]', () => {
    const { getMsg } = require('./baseApi');
    const msg = getMsg({
      errorCode: 'network.error',
      message: { detail: 'request failed' } as any,
    });

    expect(msg).toContain('request failed');
    expect(msg).not.toContain('[object Object]');
  });

  it.each([['zh-CN', 'Pipeline 脚本语法错误'], ['en-US', 'Pipeline script syntax error']])('translates Pipeline validation errors in %s and retains parser details', async (language, expected) => {
    const translator = require('i18next').createInstance();
    await translator.init({ lng: language, resources: { [language]: { translation: require(`../i18n/locales/${language}/translation.json`) } } });
    const mockedI18n = require('../i18n').default;
    const original = mockedI18n.t;
    mockedI18n.t = translator.t.bind(translator);
    try {
      const { getMsg } = require('./baseApi');
      const message = getMsg({ errorCode: 'params.pipeline.syntax_invalid', message: 'unexpected EOF at line 1' });
      expect(message).toContain(expected);
      expect(message).toContain('unexpected EOF at line 1');
      expect(message).not.toContain('api.');
    } finally { mockedI18n.t = original; }
  });
});

describe('fetchWithIntercept', () => {
  beforeEach(() => {
    jest.resetModules();
    jest.clearAllMocks();
  });

  it('translates invalid regex responses and preserves their filter error message', async () => {
    const { alertError } = require('src/helper/helper');
    const { fetchBaseQuery } = require('@reduxjs/toolkit/query/react');
    fetchBaseQuery.mockImplementation(() => jest.fn().mockResolvedValue({ data: {
      code: 400, success: false, errorCode: 'params.filter.invalid_regex', message: 'invalid regular expression',
    } }));
    const { fetchWithIntercept } = require('./baseApi');
    await expect(fetchWithIntercept('/api/datakit/list', {} as any, {} as any)).rejects.toBe('invalid regular expression');
    expect(alertError).toHaveBeenCalledWith('api.params.filter.invalid_regex: invalid regular expression');
  });

  it('shows formatted backend error details when fetchBaseQuery returns error.data', async () => {
    const { alertError } = require('src/helper/helper');
    const { fetchBaseQuery } = require('@reduxjs/toolkit/query/react');
    const backendError = {
      errorCode: 'permission.denied',
      message: { detail: 'permission missing' },
    };
    fetchBaseQuery.mockImplementation(() => jest.fn().mockResolvedValue({
      data: undefined,
      error: {
        status: 403,
        data: backendError,
      },
    }));

    const { fetchWithIntercept } = require('./baseApi');

    await expect(fetchWithIntercept('/api/test', {} as any, {} as any)).rejects.toEqual(backendError);
    expect(alertError).toHaveBeenCalledWith(expect.stringContaining('permission missing'));
    expect(alertError).not.toHaveBeenCalledWith('Unexpected server error');
  });

  it.each(['application', 'http'])('signals %s session expiry without purging editor state or showing a permission toast', async (kind) => {
    const { alertError } = require('src/helper/helper');
    const { clearStore } = require('.');
    const { fetchBaseQuery } = require('@reduxjs/toolkit/query/react');
    const expired = { code: 401, success: false, errorCode: 'session.expired' };
    fetchBaseQuery.mockImplementation(() => jest.fn().mockResolvedValue(kind === 'application'
      ? { data: expired } : { error: { status: 401, data: expired } }));
    const listener = jest.fn();
    window.addEventListener('dca-session-expired', listener);
    const { fetchWithIntercept } = require('./baseApi');
    await expect(fetchWithIntercept('/api/test', {} as any, {} as any)).resolves.toEqual({
      error: { status: 401, data: expired },
    });
    expect(listener).toHaveBeenCalledTimes(1);
    expect(alertError).not.toHaveBeenCalled();
    expect(clearStore).not.toHaveBeenCalled();
    window.removeEventListener('dca-session-expired', listener);
  });

  it('falls back to a generic error when neither data nor structured error details exist', async () => {
    const { alertError } = require('src/helper/helper');
    const { fetchBaseQuery } = require('@reduxjs/toolkit/query/react');
    fetchBaseQuery.mockImplementation(() => jest.fn().mockResolvedValue({
      data: undefined,
      error: undefined,
    }));

    const { fetchWithIntercept } = require('./baseApi');

    await expect(fetchWithIntercept('/api/test', {} as any, {} as any)).rejects.toThrow('empty response data');
    expect(alertError).toHaveBeenCalledWith('Unexpected server error');
  });

  it('does not report aborted fetches as unexpected server errors', async () => {
    const { alertError } = require('src/helper/helper');
    const { fetchBaseQuery } = require('@reduxjs/toolkit/query/react');
    const consoleSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    const abortError = {
      status: 'FETCH_ERROR',
      error: 'AbortError: The user aborted a request.',
    };
    fetchBaseQuery.mockImplementation(() => jest.fn().mockResolvedValue({
      data: undefined,
      error: abortError,
    }));

    const { fetchWithIntercept } = require('./baseApi');

    await expect(fetchWithIntercept('/api/test', {} as any, {} as any)).rejects.toEqual(abortError);
    expect(alertError).not.toHaveBeenCalled();
    expect(consoleSpy).not.toHaveBeenCalled();
    consoleSpy.mockRestore();
  });
});

describe('baseApi logging', () => {
  it('does not log every intercepted response to the browser console', () => {
    const source = fs.readFileSync(path.join(__dirname, 'baseApi.ts'), 'utf8');

    expect(source).not.toContain('console.log(');
  });
});
