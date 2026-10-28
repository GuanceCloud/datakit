import type { ThemeConfig } from 'antd';

type BrandConfig = {
  brandName: string;
  theme: ThemeConfig;
};

export function createDCATheme(config: BrandConfig): ThemeConfig {
  const { theme } = config;
  const components = theme.components || {};
  const isTrueWatch = config.brandName === 'truewatch';
  const accent = theme.token?.colorPrimary || '#2F61CC';
  const accentHover = isTrueWatch ? '#f15b5e' : '#4d7ee6';
  const selectionBg = isTrueWatch ? '#fff1f0' : '#edf3ff';

  return {
    ...theme,
    token: {
      ...theme.token,
      fontSize: 14,
      borderRadius: 6,
      colorText: '#202936',
      colorBorder: '#d9dfe7',
      colorBgLayout: '#f5f7fa',
      colorLink: '#2f61cc',
      colorInfo: '#2f61cc',
    },
    components: {
      ...components,
      Tabs: {
        ...components.Tabs,
        itemSelectedColor: isTrueWatch ? '#222222' : accent,
        inkBarColor: accent,
        itemHoverColor: accentHover,
      },
      Checkbox: { colorPrimary: accent, colorPrimaryHover: accentHover },
      Select: { optionSelectedBg: selectionBg },
      Pagination: { colorPrimary: accent, colorPrimaryHover: accentHover },
      Table: { headerBg: '#f7f9fc', rowSelectedBg: selectionBg },
      // TrueWatch uses red for selection and blue for actions, as in the legacy UI.
      Button: {
        ...components.Button,
        colorPrimary: components.Button?.colorPrimary,
        colorPrimaryHover: components.Button?.colorPrimaryHover || '#4d7ee6',
        colorPrimaryActive: isTrueWatch ? components.Button?.colorPrimaryActive : '#244da8',
      },
      Switch: { ...components.Switch },
    },
  };
}
