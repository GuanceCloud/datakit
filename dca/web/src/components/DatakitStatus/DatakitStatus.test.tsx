import { render, screen } from '@testing-library/react';
import DatakitStatus from './DatakitStatus';

jest.mock('antd', () => ({
  Tooltip: ({ children }: any) => <div>{children}</div>,
}));

jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

describe('DatakitStatus', () => {
  it('renders current datakit status text', () => {
    render(<DatakitStatus datakit={{ status: 'running' } as any} />);
    expect(screen.getByText('status.running')).toBeInTheDocument();
  });

  it('falls back to unknown when status is missing', () => {
    render(<DatakitStatus datakit={{} as any} />);
    expect(screen.getByText('status.unknown')).toBeInTheDocument();
  });

  it('marks a running row that has no live session', () => {
    render(<DatakitStatus datakit={{ status: 'running', alive: false } as any} />);
    expect(screen.getByText('status.session_lost')).toBeInTheDocument();
    expect(screen.queryByText('status.running')).toBeNull();
  });
});
