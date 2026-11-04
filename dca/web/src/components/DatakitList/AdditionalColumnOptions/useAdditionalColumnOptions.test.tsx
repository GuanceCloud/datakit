import { act, renderHook } from '@testing-library/react';
import { useAdditionalColumnOptions } from './useAdditionalColumnOptions';

const mockT = (key: string) => `translated:${key}`;

jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: mockT,
  }),
}));

describe('useAdditionalColumnOptions', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('loads defaults, translates titles and toggles visibility', () => {
    const { result } = renderHook(() => useAdditionalColumnOptions());

    expect(result.current.translatedColumns.host_name.title).toBe('translated:host_name');
    expect(result.current.translatedColumns.datakit_version.isVisible).toBe(true);

    act(() => {
      result.current.handleColumnToggle('environment');
    });

    expect(result.current.translatedColumns.environment.isVisible).toBe(true);
    expect(localStorage.getItem('datakit_columns')).toContain('"environment"');
  });

  it('drops invalid local storage payloads', () => {
    localStorage.setItem('datakit_columns', 'not-json');
    renderHook(() => useAdditionalColumnOptions());

    expect(localStorage.getItem('datakit_columns')).toBeNull();
  });

  it('restores the legacy hidden version once, retaining other saved columns and later choices', () => {
    localStorage.setItem('datakit_columns', JSON.stringify({
      datakit_version: { key: 'datakit_version', title: 'datakit_version', isVisible: false },
      ip: { key: 'ip', title: 'IP', isVisible: false },
      environment: { key: 'environment', title: 'environment', isVisible: true },
    }));
    const first = renderHook(() => useAdditionalColumnOptions());
    expect(first.result.current.translatedColumns.datakit_version.isVisible).toBe(true);
    expect(first.result.current.translatedColumns.ip.isVisible).toBe(false);
    expect(first.result.current.translatedColumns.environment.isVisible).toBe(true);
    act(() => first.result.current.handleColumnToggle('datakit_version'));
    first.unmount();
    const second = renderHook(() => useAdditionalColumnOptions());
    expect(second.result.current.translatedColumns.datakit_version.isVisible).toBe(false);
    expect(second.result.current.translatedColumns.environment.isVisible).toBe(true);
  });

  it('does not mutate default visibility when a column is toggled', () => {
    const first = renderHook(() => useAdditionalColumnOptions());
    act(() => first.result.current.handleColumnToggle('datakit_version'));
    first.unmount();
    localStorage.clear();
    const second = renderHook(() => useAdditionalColumnOptions());
    expect(second.result.current.translatedColumns.datakit_version.isVisible).toBe(true);
  });
});


it('migrates and changes AIX column preferences without touching DataKit preferences', () => {
  localStorage.clear();
  const native = JSON.stringify({ ip: { key: 'ip', isVisible: false } });
  localStorage.setItem('datakit_columns', native);
  const aix = renderHook(() => useAdditionalColumnOptions('datakitaix_columns'));
  act(() => aix.result.current.handleColumnToggle('environment'));
  expect(aix.result.current.translatedColumns.environment.isVisible).toBe(true);
  expect(localStorage.getItem('datakit_columns')).toBe(native);
  expect(localStorage.getItem('datakit_columns_schema')).toBeNull();
  expect(localStorage.getItem('datakitaix_columns_schema')).toBe('2');
  aix.unmount();
  const normal = renderHook(() => useAdditionalColumnOptions());
  expect(normal.result.current.translatedColumns.environment.isVisible).toBe(false);
  expect(normal.result.current.translatedColumns.ip.isVisible).toBe(false);
});
