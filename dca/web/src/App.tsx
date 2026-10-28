import { App as AntdApp, ConfigProvider } from "antd";
import { RouterProvider, } from "react-router-dom";
import { useLayoutEffect } from 'react';
import { useTranslation } from 'react-i18next';
import zhCN from 'antd/locale/zh_CN';
import enUS from 'antd/locale/en_US';

import router from './router'

import 'antd/dist/reset.css';
import config from './config'
import SessionExpired from './components/Login/SessionExpired'
import { createDCATheme } from './theme'
import './theme.scss'

const theme = createDCATheme(config)

function App() {
  const { i18n } = useTranslation();
  const language = i18n.resolvedLanguage || i18n.language || config.defaultLang;
  useLayoutEffect(() => {
    const element = document.documentElement;
    const previousBrand = element.getAttribute('data-dca-brand');
    element.setAttribute('data-dca-brand', config.brandName);
    return () => {
      if (previousBrand === null) element.removeAttribute('data-dca-brand');
      else element.setAttribute('data-dca-brand', previousBrand);
    };
  }, []);

  return (
    <ConfigProvider
      theme={theme}
      locale={language.toLowerCase().startsWith('zh') ? zhCN : enUS}
    >
      <AntdApp style={{ height: "100%" }}>
        <RouterProvider router={router} />
        <SessionExpired />
      </AntdApp>
    </ConfigProvider>
  );
}

export default App;
