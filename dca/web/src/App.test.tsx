import React from 'react';
import { render, screen, within } from '@testing-library/react';
import App from './App';

let mockLanguage = 'enUS';
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { resolvedLanguage: mockLanguage } }) }));

jest.mock('./router', () => ({
  __esModule: true,
  default: { routes: [] },
}));

jest.mock('react-router-dom', () => ({
  RouterProvider: () => {
    const { Modal, Table } = require('antd');
    return <div>router mounted<Modal open title="locale-probe"><Table columns={[]} dataSource={[]} /></Modal></div>;
  },
}));

beforeEach(() => {
  mockLanguage = 'enUS';
  Object.defineProperty(window, 'matchMedia', { writable: true, value: jest.fn().mockImplementation((query) => ({
    matches: false, media: query, onchange: null,
    addListener: jest.fn(), removeListener: jest.fn(),
    addEventListener: jest.fn(), removeEventListener: jest.fn(), dispatchEvent: jest.fn(),
  })) });
});

test('renders app router', () => {
  render(<App />);
  const linkElement = screen.getByText(/router mounted/i);
  expect(linkElement).toBeInTheDocument();
});

test('updates Ant Design dialog buttons and empty states when the page language changes', () => {
  mockLanguage = 'enUS';
  const view = render(<App />);
  const dialog = () => within(screen.getByRole('dialog', { name: 'locale-probe' }));
  expect(dialog().getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
  expect(dialog().getByRole('button', { name: 'OK' })).toBeInTheDocument();
  expect(dialog().getAllByText('No data').length).toBeGreaterThan(0);
  mockLanguage = 'zhCN';
  view.rerender(<App />);
  expect(dialog().getByRole('button', { name: /取\s*消/ })).toBeInTheDocument();
  expect(dialog().getByRole('button', { name: /确\s*定/ })).toBeInTheDocument();
  expect(dialog().getAllByText('暂无数据').length).toBeGreaterThan(0);
});
