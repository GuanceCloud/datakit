// @ts-nocheck
import React from 'react'
import { act, fireEvent, render, screen } from '@testing-library/react'
class MockWebSocket {
  static instances: MockWebSocket[] = []
  handlers = {}
  constructor(public url: string) { MockWebSocket.instances.push(this) }
  addEventListener(type, handler) { (this.handlers[type] ||= []).push(handler) }
  close() {}
  emit(type, event = {}) { (this.handlers[type] || []).forEach(fn => fn(event)) }
}
jest.mock('src/api/api', () => ({ downloadLogFile: jest.fn(), getQueryPath: (path, params) => path + '?' + new URLSearchParams(params) }))
jest.mock('src/helper/helper', () => ({ alertError: jest.fn() }))
jest.mock('src/hooks/useIsAdmin', () => ({ useIsAdmin: () => false, useCanManageDatakit: () => true }))
jest.mock('../DkInfo', () => ({ DkInfoContext: require('react').createContext({ datakit: { id: 'dk-1', host_name: 'host-1', status: 'running' } }) }))
jest.mock('react-i18next', () => {
 const locale = require('../../../i18n/locales/en-US/translation.json')
 return { useTranslation: () => ({ t: (key, params = {}) => {
  let text = key.split('.').reduce((v, k) => v?.[k], locale) || key
  Object.entries(params).forEach(([k, v]) => { text = text.replace(`{{${k}}}`, v) })
  return text
 } }) }
})
jest.mock('antd', () => require('./Log.testMocks'))
const Log = require('./Log').default
const mockDkInfoContext = require('../DkInfo').DkInfoContext
const receive = (text, socket = MockWebSocket.instances.at(-1)) => act(() => { socket.emit('message', { data: text }); jest.advanceTimersByTime(110) })
beforeEach(() => { jest.useFakeTimers(); MockWebSocket.instances = []; global.WebSocket = MockWebSocket; global.fetch = jest.fn().mockResolvedValue({ status: 200, json: async () => ({ code: 200 }) }) })
afterEach(() => { jest.useRealTimers() })
it('waits for complete lines, redacts split secrets, and retains stack traces during filtering', () => {
 render(<Log />)
 receive('2026-10-19 12:00:00 ERROR token=sec')
 expect(screen.queryByText(/token=sec/)).not.toBeInTheDocument()
 receive('ret\n  at run.go:1\n2026-10-19 12:00:01 INFO message ERROR\n')
 fireEvent.change(screen.getByLabelText('Log level'), { target: { value: 'ERROR' } })
 expect(screen.getByText(/token=\*\*\*\*\*\*/)).toBeInTheDocument()
 expect(screen.getByText(/at run.go:1/)).toBeInTheDocument()
 expect(screen.queryByText(/message ERROR/)).not.toBeInTheDocument()
})
it('buffers while paused, reports new lines, and resumes without losing content', () => {
 render(<Log />); receive('INFO first\n')
 fireEvent.click(screen.getByTitle('Pause display')); receive('WARN next\nERROR third\n')
 expect(screen.queryByText('WARN next')).not.toBeInTheDocument()
 expect(screen.getByText('Display paused; 2 new lines')).toBeInTheDocument()
 fireEvent.click(screen.getByTitle('Resume display'))
 expect(screen.getByText('WARN next')).toBeInTheDocument()
 expect(screen.getByText('INFO first')).toBeInTheDocument()
})
it('stops following when scrolling up and buffers until returning to latest', () => {
 render(<Log />); receive('INFO original\n')
 const content = screen.getByLabelText('Log content')
 Object.defineProperties(content, { scrollHeight: { value: 2000, configurable: true }, clientHeight: { value: 100, configurable: true } })
 fireEvent.wheel(content); content.scrollTop = 300; fireEvent.scroll(content); receive('INFO arriving\n')
 expect(screen.queryByText('INFO arriving')).not.toBeInTheDocument()
 expect(screen.getByText('Reading earlier logs; 1 new lines')).toBeInTheDocument()
 fireEvent.click(screen.getByText('Back to latest'))
 expect(screen.getByText('INFO arriving')).toBeInTheDocument()
})
it('preserves existing lines through automatic reconnect and rejects stale socket events', async () => {
 render(<Log />); receive('INFO retained\n')
 const old = MockWebSocket.instances[0]
 await act(async () => { old.emit('close'); await Promise.resolve(); await Promise.resolve() })
 act(() => { jest.advanceTimersByTime(1000) })
 expect(MockWebSocket.instances).toHaveLength(2)
 receive('INFO stale\n', old); receive('INFO current\n')
 expect(screen.getByText('INFO retained')).toBeInTheDocument()
 expect(screen.queryByText('INFO stale')).not.toBeInTheDocument()
 expect(screen.getByText('INFO current')).toBeInTheDocument()
})
it('handles structured source errors and does not render them as log data', () => {
 render(<Log />)
 receive(JSON.stringify({ protocol: 'dca-log-v1', kind: 'error', code: 'stdout.not.supported' }))
 expect(screen.getByRole('alert')).toHaveTextContent('stdout')
 expect(screen.queryByText(/"protocol"/)).not.toBeInTheDocument()
})
it('preserves content on session expiry and reconnects after session restoration', () => {
 render(<Log />); receive('INFO retained\n')
 act(() => window.dispatchEvent(new Event('dca-session-expired')))
 expect(screen.getByText('Session expired')).toBeInTheDocument()
 expect(screen.getByText('INFO retained')).toBeInTheDocument()
 act(() => window.dispatchEvent(new Event('dca-session-restored')))
 expect(MockWebSocket.instances).toHaveLength(2)
})
it('retains search filters while switching host and clears old host content', () => {
 const view = render(<mockDkInfoContext.Provider value={{ datakit: { id: 'dk-1', host_name: 'host-1', status: 'running' } }}><Log /></mockDkInfoContext.Provider>); receive('INFO host one\n')
 fireEvent.change(screen.getByLabelText('Search loaded logs'), { target: { value: 'host' } })
 view.rerender(<mockDkInfoContext.Provider value={{ datakit: { id: 'dk-2', host_name: 'host-2', status: 'running' } }}><Log /></mockDkInfoContext.Provider>)
 expect(screen.queryByText('INFO host one')).not.toBeInTheDocument()
 expect(screen.getByLabelText('Search loaded logs')).toHaveValue('host')
 expect(MockWebSocket.instances.at(-1).url).toContain('dk-2')
})
it('distinguishes empty search results and scopes search to the local buffer', () => {
 render(<Log />); receive('INFO hello\n')
 fireEvent.change(screen.getByLabelText('Search loaded logs'), { target: { value: 'missing' } })
 expect(screen.getByText(/No matching loaded logs/)).toBeInTheDocument()
 expect(screen.getByText(/Search loaded content only/)).toBeInTheDocument()
})
it('displays context and copies a line', async () => {
 Object.defineProperty(navigator, 'clipboard', { value: { writeText: jest.fn().mockResolvedValue(undefined) }, configurable: true })
 render(<Log />); receive('ERROR failed\n  stack\n')
 await act(async () => fireEvent.click(screen.getByLabelText('Copy line 1')))
 expect(navigator.clipboard.writeText).toHaveBeenCalledWith('ERROR failed')
 fireEvent.click(screen.getByLabelText('View context for line 1'))
 expect(screen.getByRole('dialog')).toHaveTextContent('stack')
})

it('keeps already loaded content when the same host goes offline', () => {
 const host = { id: 'dk-1', host_name: 'host-1', status: 'running' }
 const view = render(<mockDkInfoContext.Provider value={{ datakit: host }}><Log /></mockDkInfoContext.Provider>)
 receive('INFO retained offline\n')
 view.rerender(<mockDkInfoContext.Provider value={{ datakit: { ...host, status: 'offline' } }}><Log /></mockDkInfoContext.Provider>)
 expect(screen.getByText('Host offline')).toBeInTheDocument()
 expect(screen.getByText('INFO retained offline')).toBeInTheDocument()
})

it('offers file download to a DataKit manager without requiring an owner role', () => {
 render(<Log />)
 expect(screen.getByText('Download log file')).toBeInTheDocument()
})

it('retries transient framed errors while the DataKit reconnects to DCA', async () => {
 render(<Log />); receive('INFO retained\n')
 await act(async () => {
  MockWebSocket.instances[0].emit('message', { data: JSON.stringify({ protocol: 'dca-log-v1', kind: 'error', code: 'datakit.offline' }) })
  await Promise.resolve(); await Promise.resolve()
 })
 act(() => jest.advanceTimersByTime(1000))
 expect(MockWebSocket.instances).toHaveLength(2)
 expect(screen.getByText('INFO retained')).toBeInTheDocument()
})

it('resolves the same connection identity when registration replaces its database ID', async () => {
 global.fetch = jest.fn().mockImplementation(async url => ({ status: 200, json: async () => url.includes('listByID') ? { content: [{ id: 'new-row', conn_id: 'same-connection' }] } : { code: 200 } }))
 render(<mockDkInfoContext.Provider value={{ datakit: { id: 'old-row', conn_id: 'same-connection', host_name: 'host-1', status: 'running' } }}><Log /></mockDkInfoContext.Provider>)
 receive('INFO retained identity\n')
 await act(async () => { MockWebSocket.instances[0].emit('close'); for (let i = 0; i < 8; i++) await Promise.resolve() })
 act(() => jest.advanceTimersByTime(1000))
 expect(MockWebSocket.instances.at(-1).url).toContain('new-row')
 expect(screen.getByText('INFO retained identity')).toBeInTheDocument()
})

it('pages earlier logs using original offsets and keeps the live connection on capacity change', async () => {
 render(<Log />)
 receive(JSON.stringify({protocol:'dca-log-v1',kind:'page',file:'identity',text:'INFO current\n',offsets:[100],start:100,end:113,hasMore:true}))
 global.fetch = jest.fn().mockResolvedValue({ok:true,status:200,json:async()=>({success:true,content:{file:'identity',end:100,text:'ERROR earlier\n',offsets:[0]}})})
 await act(async () => fireEvent.click(screen.getByText('Load earlier logs')))
 expect(global.fetch.mock.calls[0][0]).toContain('before=100')
 expect(screen.getByText('ERROR earlier')).toBeInTheDocument()
 expect(screen.getByText('INFO current')).toBeInTheDocument()
 expect(screen.getByText('Load earlier logs')).toBeDisabled()
 fireEvent.change(screen.getByLabelText('Buffer capacity'), {target:{value:'50000'}})
 expect(MockWebSocket.instances).toHaveLength(1)
 expect(screen.getByText(/up to 50,000 lines/)).toBeInTheDocument()
})
it('ignores a pending history response after clearing the view', async () => {
 render(<Log />)
 receive(JSON.stringify({protocol:'dca-log-v1',kind:'page',file:'identity',text:'INFO current\n',offsets:[100]}))
 let resolve
 global.fetch = jest.fn().mockImplementation(()=>new Promise(r=>{resolve=r}))
 fireEvent.click(screen.getByText('Load earlier logs'))
 fireEvent.click(screen.getByTitle('Clear display'))
 await act(async()=>resolve({ok:true,status:200,json:async()=>({success:true,content:{file:'identity',end:100,text:'INFO stale\n',offsets:[0]}})}))
 expect(screen.queryByText('INFO stale')).not.toBeInTheDocument()
})
it('virtualizes a large cache and deduplicates the reconnect snapshot by file position', () => {
 const view=render(<Log />)
 fireEvent.change(screen.getByLabelText('Buffer capacity'), {target:{value:'50000'}})
 const frame={protocol:'dca-log-v1',kind:'page',file:'identity',text:Array.from({length:50000},(_,i)=>`INFO row ${i}\n`).join(''),offsets:Array.from({length:50000},(_,i)=>i*20)}
 receive(JSON.stringify(frame))
 expect(view.container.querySelectorAll('[data-log-id]').length).toBeLessThan(100)
 expect(screen.getByText(/50000 \/ 50000/)).toBeInTheDocument()
 receive(JSON.stringify(frame))
 expect(screen.getByText(/50000 \/ 50000/)).toBeInTheDocument()
})
