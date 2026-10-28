import { boundedLogs, filterLogs, LogLineBuffer, logHeader, MAX_BUFFER_CHARS, prependLogPage } from './logStream'

it('joins split records and CRLF without dropping blank lines or Chinese text', () => {
  const b = new LogLineBuffer()
  expect(b.push('2026-10-19 12:00:00 INFO 中')).toEqual([])
  expect(b.push('文\r')).toEqual([])
  expect(b.push('\n\nnext\n').map(line => line.text)).toEqual(['2026-10-19 12:00:00 INFO 中文', '', 'next'])
})
it('redacts credentials split over chunks before exposing a line', () => {
  const b = new LogLineBuffer()
  b.push('INFO token=secr')
  expect(b.push('et password="hidden"\n')[0].text).toBe('INFO token=****** password="******"')
})
it('reads only header levels and keeps stack traces with their entry', () => {
  const lines = new LogLineBuffer().push('2026-10-19 12:00:00 INFO message contains ERROR\n2026-10-19 12:00:01 ERROR failed\n  at run.go:1\n2026-10-19 12:00:02 WARN next\n')
  expect(filterLogs(lines, 'ERROR', '').map(l => l.text)).toEqual(['2026-10-19 12:00:01 ERROR failed', '  at run.go:1'])
  expect(filterLogs(lines, 'ALL', 'run.go')).toHaveLength(2)
  expect(logHeader('2026-10-19T12:00:00.123+0800 [WARN] test').level).toBe('WARN')
  expect(logHeader('[GIN] 2026/10/19 - 12:00:00 | 200').level).toBeUndefined()
})
it('bounds lines and bytes with stable increasing IDs', () => {
  const b = new LogLineBuffer()
  const result = boundedLogs(b.push(Array.from({ length: 1200 }, (_, i) => `INFO row ${i}\n`).join('')), 1000)
  expect(result.lines).toHaveLength(1000)
  expect(result.dropped).toBe(200)
  expect(result.lines[0].id).toBe(201)
  expect(boundedLogs([{ id: 1, entry: 1, text: 'a'.repeat(MAX_BUFFER_CHARS) }, { id: 2, entry: 2, text: 'b' }]).lines.map(l => l.id)).toEqual([2])
})
it('discards oversized incomplete records with an explicit counter and resumes at a newline', () => {
  const b = new LogLineBuffer()
  b.push('x'.repeat(MAX_BUFFER_CHARS + 1))
  expect(b.dropped).toBe(1)
  expect(b.push('remaining\nINFO safe\n').map(l => l.text)).toEqual(['INFO safe'])
})
it('clears an incomplete record at a connection boundary', () => {
  const b = new LogLineBuffer()
  b.push('old incomplete')
  b.resetPartial()
  expect(b.push('INFO new\n')[0].text).toBe('INFO new')
})

it('accounts for UTF-8 bytes rather than character count in the buffer limit', () => {
 const lines = new LogLineBuffer().push(Array.from({length: 20}, () => 'INFO ' + '中'.repeat(400000) + '\n').join(''))
 expect(boundedLogs(lines).lines).toHaveLength(17)
})

it('prepends history with unique IDs, original offsets, and joined stack entries', () => {
 const current = new LogLineBuffer().push('  at run.go:2\nINFO next\n')
 const all = prependLogPage('ERROR failure\n  at run.go:1\n', [0, 14], 'file', current)
 expect(new Set(all.map(line => line.id)).size).toBe(4)
 expect(all[0].offset).toBe(0)
 expect(filterLogs(all, 'ERROR', '').map(line => line.text)).toEqual(['ERROR failure', '  at run.go:1', '  at run.go:2'])
 expect(boundedLogs(all, 2, false).lines.map(line => line.text)).toEqual(['ERROR failure', '  at run.go:1'])
})
