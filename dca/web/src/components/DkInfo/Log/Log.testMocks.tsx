// @ts-nocheck
 const React = require('react')
module.exports = {
  Button: ({ children, title, onClick, icon, disabled, ...props }) => <button title={title} onClick={onClick} disabled={disabled} aria-label={props['aria-label']}>{icon}{children}</button>,
  Dropdown: ({ children, menu }) => <div>{children}{menu.items.map(item => <button key={item.key} disabled={item.disabled} onClick={() => menu.onClick({ key: item.key })}>{item.label}</button>)}</div>,
  Input: React.forwardRef(({ placeholder, value, onChange, onPressEnter, ...props }, ref) => <input ref={ref} aria-label={props['aria-label']} placeholder={placeholder} value={value} onChange={onChange} onKeyDown={e => e.key === 'Enter' && onPressEnter?.(e)} />),
  Select: ({ value, options, onChange, ...props }) => <select aria-label={props['aria-label']} value={value} onChange={e => onChange(options.find(o => String(o.value) === e.target.value).value)}>{options.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}</select>,
  Switch: ({ checked, onChange, ...props }) => <input aria-label={props['aria-label']} type="checkbox" checked={checked} onChange={e => onChange(e.target.checked)} />,
  Tag: ({ children }) => <span>{children}</span>,
  Modal: ({ open, children, footer, onCancel }) => open ? <div role="dialog">{children}{footer}<button onClick={onCancel}>Close</button></div> : null,
  message: { success: jest.fn(), error: jest.fn() },
 }
