import guance from './config/config.guance';
import truewatch from './config/config.truewatch';
import { createDCATheme } from './theme';

describe('brand themes', () => {
  it('preserves TrueWatch red selection and blue actions through hover and active states', () => {
    const theme = createDCATheme(truewatch);
    expect(theme.token?.colorPrimary).toBe('#ec3c40');
    expect(theme.components?.Tabs).toMatchObject({ inkBarColor: '#ec3c40', itemSelectedColor: '#222222' });
    expect(theme.components?.Checkbox?.colorPrimary).toBe('#ec3c40');
    expect(theme.components?.Pagination?.colorPrimary).toBe('#ec3c40');
    expect(theme.components?.Button).toMatchObject({
      colorPrimary: '#2F61CC', colorPrimaryHover: '#4d7ee6', colorPrimaryActive: '#2F61CC',
    });
    expect(theme.components?.Switch).toMatchObject({ colorPrimary: '#2F61CC', colorPrimaryHover: '#4d7ee6' });
    expect(theme.components?.Table?.rowSelectedBg).toBe('#fff1f0');
  });

  it('keeps the current Guance blue theme and selection surfaces', () => {
    const theme = createDCATheme(guance);
    expect(theme.components?.Tabs).toMatchObject({ inkBarColor: '#2F61CC', itemSelectedColor: '#2F61CC' });
    expect(theme.components?.Checkbox?.colorPrimary).toBe('#2F61CC');
    expect(theme.components?.Table?.rowSelectedBg).toBe('#edf3ff');
    expect(theme.components?.Button).toMatchObject({
      colorPrimary: '#2F61CC', colorPrimaryHover: '#4d7ee6', colorPrimaryActive: '#244da8',
    });
  });
});
